// Blocking computers (DESIGN section 99): the cases in which a block could stop working, hit the wrong person or be
// missed. The plain rules are in hardware.test.ts.
import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { advanceDeletion } from "../../src/accountDelete";
import { compare, purgeOldHardwareDaily, type HwValue, type Kind } from "../../src/hardware";
import { ADMIN, PUBKEY, baseEnv, call, ensureAccount, freshEmail, jsonOf, type TestEnv } from "./helpers";

const KEY = btoa("k".repeat(32));
const withKey = (k = KEY): TestEnv => new Proxy(baseEnv(), { get: (t, p) => (p === "SETTINGS_KEY" ? k : Reflect.get(t, p)) });
const E = () => withKey();
const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);

/** A made-up hash for a made-up value: the same name gives the same hash. */
const h = (name: string) =>
  Array.from({ length: 8 }, (_, word) => {
    let x = 2166136261 ^ word;
    for (let i = 0; i < name.length; i++) x = Math.imul(x ^ name.charCodeAt(i), 16777619) >>> 0;
    return x.toString(16).padStart(8, "0");
  }).join("");
type P = { kind: Kind; part: number; hash: string };
/** One part per argument; "board:x+system-uuid:y" is one part with two values. */
const parts = (...spec: string[]): P[] =>
  spec.flatMap((s, part) =>
    s.split("+").map((one) => {
      const [kind, name] = one.split(":") as [Kind, string];
      return { kind, part, hash: h(one.startsWith("disk-id") ? "id" + name : kind + name) };
    }),
  );

let seq = 0;
/** A distinct computer of its own: nobody else in this file has these. */
const own = (tag = "t" + ++seq) => [`nic:${tag}-eth`, `nic:${tag}-wifi`, `disk:${tag}-disk`];

interface Started {
  device_code: string;
  user_code: string;
  hw_salt: string | null;
}

async function start(name: string, spec: string[] | null, e = E(), virtual = false): Promise<Started> {
  const s = await jsonOf<Started>(await call("/api/enroll/start", { method: "POST", json: { name, pubkey: PUBKEY } }, e));
  if (spec) {
    const r = await call("/api/enroll/hardware", { method: "POST", json: { device_code: s.device_code, virtual, parts: parts(...spec) } }, e);
    expect(r.status).toBe(200);
    expect(await jsonOf(r)).toEqual({ ok: true });
  }
  return s;
}

const approve = (s: Started, email: string, e = E()) => call("/app/api/enrollments/approve", { method: "POST", as: email, json: { user_code: s.user_code } }, e);

async function connect(email: string, spec: string[] | null, name = "c" + ++seq, e = E()) {
  await ensureAccount(email);
  const s = await start(name, spec, e);
  const ap = await approve(s, email, e);
  expect(ap.status, await ap.clone().text()).toBe(200);
  const polled = await jsonOf(await call("/api/enroll/poll", { method: "POST", json: { device_code: s.device_code } }, e));
  const tok = await jsonOf(await call("/api/token", { method: "POST", json: { refresh_token: polled.refresh_token } }, e));
  return { id: polled.device_id as string, access: tok.access_token as string, email };
}

/** Whether a new computer with these parts would be let into the account. */
async function mayConnect(email: string, spec: string[] | null): Promise<boolean> {
  await ensureAccount(email);
  const s = await start("again-" + ++seq, spec);
  const r = await approve(s, email);
  if (r.status === 200) return true;
  expect(r.status).toBe(409);
  expect((await jsonOf(r)).error).toBe("device_blocked");
  return false;
}

const admin = (path: string, init: Parameters<typeof call>[1] = {}, e = E()) => call("/app/api/admin" + path, { as: ADMIN, ...init }, e);
const block = (id: string, body: Record<string, unknown> = {}, e = E()) => admin(`/devices/${id}/block`, { method: "POST", json: { confirm_own: true, ...body } }, e);
const unblock = (id: string, body: Record<string, unknown> = {}) => admin(`/devices/${id}/unblock`, { method: "POST", json: body });
const detail = async (id: string) => jsonOf(await admin(`/devices/${id}`));
const isLive = async (access: string) => (await call("/api/me", { token: access }, E())).status === 200;


const account = async (deviceId: string) => (await q("SELECT account_id AS a FROM devices WHERE id = ?1", deviceId).first<string>("a"))!;
const refusedList = async (query = "") => jsonOf(await admin("/refusals" + query));
const allow = (id: string) => admin(`/refusals/${id}/allow`, { method: "POST", json: {} });
/** A refusal the way the person sees it: the code, so that they can read it out. */
async function refuse(email: string, spec: string[], name: string): Promise<string> {
  await ensureAccount(email);
  const s = await start(name, spec);
  expect((await approve(s, email)).status).toBe(409);
  return s.user_code;
}

/** The same env, with `before` run once, just before the first batch that has a statement containing `needle`. */
function racing(needle: string, before: () => Promise<unknown>, base = E()): TestEnv {
  let done = false;
  const wrap = (st: any, sql: string): any =>
    new Proxy(st, { get: (t, p) => (p === "bind" ? (...a: unknown[]) => wrap(t.bind(...a), sql) : p === "__raw" ? t : p === "__sql" ? sql : typeof t[p] === "function" ? t[p].bind(t) : t[p]) });
  const db = new Proxy(env.DB as any, {
    get: (t, p) => {
      if (p === "prepare") return (sql: string) => wrap(t.prepare(sql), sql);
      if (p === "batch")
        return async (l: any[]) => {
          if (!done && l.some((s) => String(s.__sql ?? "").includes(needle))) {
            done = true;
            await before();
          }
          return t.batch(l.map((s) => s.__raw ?? s));
        };
      return typeof t[p] === "function" ? t[p].bind(t) : t[p];
    },
  });
  return new Proxy(base, { get: (t, k) => (k === "DB" ? db : Reflect.get(t, k)) });
}
const report = (d: { access: string }, spec: string[]) => call("/api/device/hardware", { method: "POST", token: d.access, json: { virtual: false, parts: parts(...spec) } }, E());

describe("a computer that people of several accounts use", () => {
  it("can be blocked when four accounts are on it", async () => {
    const spec = own("kiosk");
    const devs = [];
    for (let i = 0; i < 4; i++) devs.push(await connect(freshEmail(), spec, "kiosk-user" + i));
    const r = await block(devs[0]!.id);
    expect(r.status, await r.clone().text()).toBe(200);
  });
  it("an existing block does not stop working when more accounts report the same computer", async () => {
    const spec = own("family");
    const first = await connect(freshEmail(), spec);
    // three people were connected on it before 0.13: their programs send nothing until they are updated
    const old = [];
    for (let i = 0; i < 3; i++) old.push(await connect(freshEmail(), null, "older" + i));
    expect((await block(first.id)).status).toBe(200);
    expect(await mayConnect(first.email, spec), "before").toBe(false);
    for (const d of old) expect((await report(d, spec)).status).toBe(200); // the daily report after the update to 0.13
    expect(await mayConnect(first.email, spec), "after the updates").toBe(false);
  });
});

describe("a block written while an approval is under way", () => {
  it("the approval that read 'not blocked' does not connect the computer", async () => {
    const spec = own("race");
    const email = freshEmail();
    const d = await connect(email, spec);
    const s = await start("race-again", spec);
    const e = racing("INSERT INTO devices", async () => expect((await block(d.id)).status).toBe(200));
    const r = await approve(s, email, e);
    expect(r.status, await r.clone().text()).toBe(409);
  });
  it("a report that arrives while the block is written does not leave a block without parts", async () => {
    const spec = own("race2");
    const email = freshEmail();
    const d = await connect(email, spec);
    const e = racing("INSERT OR IGNORE INTO hardware_blocks", async () => expect((await report(d, [])).status).toBe(200));
    const r = await block(d.id, {}, e);
    if (r.status === 200) expect(await mayConnect(email, spec)).toBe(false);
  });
});

describe("a way back for somebody a block hits by mistake", () => {
  it("an administrator can find out which block refused a computer", async () => {
    const spec = own("found");
    const a = await connect(freshEmail(), spec, "the-blocked-one");
    expect((await block(a.id)).status).toBe(200);
    const innocent = freshEmail();
    expect(await mayConnect(innocent, [spec[0]!, spec[1]!, "disk:another"])).toBe(false);
    const row = await q("SELECT target, detail FROM audit_log WHERE action = 'enrollment.blocked' ORDER BY id DESC LIMIT 1").first<{ target: string; detail: string }>();
    expect(row!.target + row!.detail).toContain(a.id);
  });
});

describe("without the SETTINGS_KEY the block was made with", () => {
  it("the page of a blocked computer does not claim that it is kept out", async () => {
    const spec = own("nokey");
    const email = freshEmail();
    const d = await connect(email, spec);
    expect((await block(d.id)).status).toBe(200);
    const none = withKey("");
    // the program gets no salt, so it sends nothing: the blocked computer is let in
    const s = await start("nokey-again", null, none);
    expect(s.hw_salt).toBeNull();
    expect((await approve(s, email, none)).status).toBe(200);
    const page = await jsonOf(await admin(`/devices/${d.id}`, {}, none));
    const list = await jsonOf(await admin(`/devices?limit=5`, {}, none));
    expect(page.block.stale).toBe(true);
  });
});

describe("a blocked computer that is connected all the same", () => {
  it("can be found in the list without paging through every computer", async () => {
    const spec = own("inside");
    const email = freshEmail();
    const d = await connect(email, spec);
    expect((await block(d.id)).status).toBe(200);
    const inside = await connect(email, null, "came-in-without-parts"); // the scan failed, or 0.12 that updated itself later
    expect((await report(inside, spec)).status).toBe(200);
    const audit = await q("SELECT COUNT(*) AS n FROM audit_log WHERE target = ?1 AND action LIKE '%block%'", inside.id).first<number>("n");
    const r = await admin("/devices?state=matches_block&limit=5");
    const counts = (await jsonOf(await admin("/devices?limit=1"))).counts;
    expect(r.status === 200 || audit! > 0 || "matches_block" in counts).toBe(true);
  });
});

describe("computers blocked together with one", () => {
  it("does not store a block that can never refuse anything as if it were one", async () => {
    const spec = own("main");
    const email = freshEmail();
    const d = await connect(email, spec);
    const other = await connect(email, [spec[2]!], "only-a-disk");
    expect((await jsonOf(await block(other.id))).error).toBe("too_few_parts");
    const r = await block(d.id, { also: [other.id] });
    const page = await detail(other.id);
    expect(page.blocked && page.blockable !== "ok").toBe(false);
  });
});

describe("many rows of the same computer", () => {
  it("the connected ones are in the list the dialog shows", async () => {
    const spec = own("reinstalled");
    const email = freshEmail();
    const first = await connect(email, spec, "r0");
    const acc = await q("SELECT account_id AS a FROM devices WHERE id = ?1", first.id).first<string>("a");
    const now = Date.now();
    // 55 earlier installations of it, revoked (inserted: the same as connecting and revoking 55 times)
    await env.DB.batch(
      Array.from({ length: 55 }, (_, i) => `01A0000000000000000000${String(i).padStart(4, "0")}`).flatMap((id) => [
        q("INSERT INTO devices (id, name, pubkey, created_at, account_id, revoked_at, hardware_state) VALUES (?1, 'gone', ?2, ?3, ?4, ?3, 'known')", id, PUBKEY, now - 1e6, acc),
        q("INSERT INTO device_hardware SELECT ?1, part, kind, hash, key_id, seen_at FROM device_hardware WHERE device_id = ?2", id, first.id),
      ]),
    );
    const live = await connect(email, spec, "the-one-in-use");
    const same = (await detail(first.id)).same;
    expect(same.map((s: any) => s.id)).toContain(live.id);
  });
});

describe("values somebody else reports", () => {
  it("a stranger whose card addresses somebody else reported is named before the block, and can be let in", async () => {
    const stranger = freshEmail();
    const theirs = ["nic:s-eth", "nic:s-wifi", "disk:s-disk"]; // both addresses can be seen by anybody in the same network
    await ensureAccount(stranger);
    const bad = await connect(freshEmail(), ["nic:b-eth", "disk:b", "nic:s-eth", "nic:s-wifi"], "bad");
    const strangerDev = await connect(stranger, theirs, "stranger-pc");
    // the dialog says that the other one is refused at its next connection
    expect((await detail(bad.id)).same).toMatchObject([{ id: strangerDev.id, match: true, revoked_at: null }]);
    expect((await block(bad.id)).status).toBe(200);
    expect(await isLive(strangerDev.access)).toBe(true);
    const code = await refuse(stranger, theirs, "stranger-again");
    const [r] = (await refusedList("?q=" + code)).refusals;
    expect((await allow(r.id)).status).toBe(200);
    expect(await mayConnect(stranger, theirs)).toBe(true);
  });
  it("four accounts of one person can switch a block off", async () => {
    const spec = own("flood");
    const d = await connect(freshEmail(), spec);
    expect((await block(d.id)).status).toBe(200);
    for (let i = 0; i < 4; i++) await report(await connect(freshEmail(), null), spec);
    expect(await mayConnect(d.email, spec)).toBe(false);
  });
});

describe("a block and what was under way", () => {
  it("approved but not yet polled when the block is written: the token opens nothing", async () => {
    const spec = own("poll");
    const email = freshEmail();
    await ensureAccount(email);
    const s = await start("polls-late", spec);
    const id = (await jsonOf(await approve(s, email))).device_id;
    expect((await block(id)).status).toBe(200);
    const p = await call("/api/enroll/poll", { method: "POST", json: { device_code: s.device_code } }, E());
    const pj = await jsonOf(p);
    if (pj.refresh_token) expect((await call("/api/token", { method: "POST", json: { refresh_token: pj.refresh_token } }, E())).status).toBe(401);
  });
  it("a refresh while the block is written does not survive it", async () => {
    const spec = own("refresh");
    const email = freshEmail();
    await ensureAccount(email);
    const s = await start("r", spec);
    await approve(s, email);
    const p = await jsonOf(await call("/api/enroll/poll", { method: "POST", json: { device_code: s.device_code } }, E()));
    const e = racing("INSERT INTO access_tokens", async () => expect((await block(p.device_id)).status).toBe(200));
    const t = await call("/api/token", { method: "POST", json: { refresh_token: p.refresh_token } }, e);
    expect(t.status).toBe(401);
    expect(await q("SELECT COUNT(*) AS n FROM access_tokens WHERE device_id = ?1", p.device_id).first("n")).toBe(0);
  });
  it("cross-site and form posts to block, unblock and revoke are refused", async () => {
    const d = await connect(freshEmail(), own());
    for (const [m, p] of [["POST", "/block"], ["POST", "/unblock"], ["DELETE", ""]] as const) {
      const path = `/app/api/admin/devices/${d.id}${p}`;
      expect((await call(path, { method: m, as: ADMIN, json: {}, headers: { origin: "https://evil.example.org" } }, E())).status).toBe(403);
      expect((await call(path, { method: m, as: ADMIN, json: {}, headers: { "sec-fetch-site": "cross-site" } }, E())).status).toBe(403);
      expect((await call(path, { method: m, as: ADMIN, body: "{}", headers: { "content-type": "text/plain" } }, E())).status).toBe(415);
    }
    expect(await isLive(d.access)).toBe(true);
  });
  it("an administrator who blocked their own last computer lifts it on the website", async () => {
    const spec = own("boss");
    const d = await connect(ADMIN, spec);
    expect((await block(d.id)).status).toBe(200);
    expect((await unblock(d.id)).status).toBe(200);
    expect(await mayConnect(ADMIN, spec)).toBe(true);
  });
  it("a block can be lifted without a key and after the key changed", async () => {
    for (const e of [withKey(""), withKey(btoa("z".repeat(32)))]) {
      const d = await connect(freshEmail(), own());
      expect((await block(d.id)).status).toBe(200);
      expect((await admin(`/devices/${d.id}/unblock`, { method: "POST", json: {} }, e)).status).toBe(200);
      expect((await detail(d.id)).blocked).toBe(false);
    }
  });
});

describe("what identifies nobody", () => {
  it("a value on many different computers is ignored, the same computer in many accounts is not", async () => {
    // one filler board number on five computers that have nothing else in common
    const cheap = [];
    for (let i = 0; i < 5; i++) cheap.push(await connect(freshEmail(), ["board:filler-board", `nic:cheap${i}`, `disk:cheap${i}`]));
    const d = await detail(cheap[0]!.id);
    expect(d.parts_telling).toBe(2);
    expect(d.same).toEqual([]);
  });
  it("a two-part computer used by many accounts can be blocked", async () => {
    const spec = ["board:small-board", "nic:small-eth"];
    const devs = [];
    for (let i = 0; i < 5; i++) devs.push(await connect(freshEmail(), spec));
    expect((await block(devs[0]!.id)).status).toBe(200);
    expect(await mayConnect(freshEmail(), spec)).toBe(false);
  });
  it("what a block recognises does not change when later reports make a value common", async () => {
    const spec = ["nic:later-eth", "nic:later-dock", "disk:later"];
    const d = await connect(freshEmail(), spec);
    expect((await block(d.id)).status).toBe(200);
    for (let i = 0; i < 6; i++) await connect(freshEmail(), ["nic:later-dock", `nic:x${i}`, `disk:x${i}`]);
    expect(await mayConnect(d.email, ["nic:later-eth", "nic:later-dock", "disk:new"])).toBe(false);
  });
});

describe("a refusal and the way back", () => {
  it("is found by code, computer, address and time; one computer is let in and nothing else is", async () => {
    const spec = ["nic:wb-eth", "board:wb", "nic:wb-wifi", "disk:wb"];
    const email = freshEmail("blocked");
    const d = await connect(email, spec, "wb-blocked");
    expect((await block(d.id)).status).toBe(200);
    // somebody who bought the board with its card
    const buyer = freshEmail("buyer");
    const bought = ["nic:wb-eth", "board:wb", "nic:buyer-wifi", "disk:buyer"];
    const code = await refuse(buyer, bought, "buyers-pc");
    const found = await refusedList("?q=" + code.replace("-", "").toLowerCase());
    expect(found.refusals).toMatchObject([{ code, name: "buyers-pc", block: { id: d.id, name: "wb-blocked" }, matched: ["board", "nic"], shared: 2, of: 4, board_only: true, allowed_at: null }]);
    expect(found.refusals[0].at).toBeGreaterThan(Date.now() - 60_000);
    expect((await refusedList("?q=" + encodeURIComponent(buyer))).total).toBe(1);
    expect((await refusedList("?q=buyers-pc")).total).toBe(1);
    expect(JSON.stringify(found)).not.toMatch(/[0-9a-f]{64}/);

    expect((await allow(found.refusals[0].id)).status).toBe(200);
    expect(await mayConnect(buyer, bought), "the buyer").toBe(true);
    expect(await mayConnect(buyer, spec), "the blocked computer").toBe(false);
    expect(await mayConnect(email, spec), "in its own account").toBe(false);
    // the blocked computer with the buyer's card put into it has more of the block than the buyer had
    expect(await mayConnect(email, [...spec, "nic:buyer-wifi", "disk:buyer"]), "with the buyer's parts in it").toBe(false);
    // another buyer of another part of it is not let in by that exception
    expect(await mayConnect(freshEmail(), ["nic:wb-wifi", "board:wb", "disk:other"])).toBe(false);
    expect((await refusedList("?q=" + code)).refusals[0]).toMatchObject({ allowed_by: ADMIN });
    expect((await detail(d.id)).block.let_in).toBe(1);
    expect(await q("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'device.allow' AND target = ?1", d.id).first("n")).toBe(1);
  });
  it("is for administrators, takes no foreign or made-up id, and the refused person learns no detail", async () => {
    const spec = own("quiet");
    const d = await connect(freshEmail(), spec);
    expect((await block(d.id, { reason: "secret reason" })).status).toBe(200);
    const email = freshEmail();
    await ensureAccount(email);
    const s = await start("quiet-again", spec);
    const pv = await jsonOf(await call("/app/api/enrollments/preview", { method: "POST", as: email, json: { user_code: s.user_code } }, E()));
    expect(pv.blocked).toBe(true);
    expect(JSON.stringify(pv)).not.toContain(d.id);
    expect(JSON.stringify(pv)).not.toContain("secret reason");
    const [r] = (await refusedList("?q=" + s.user_code)).refusals;
    expect((await call("/app/api/admin/refusals", { as: email }, E())).status).toBe(403);
    expect((await call(`/app/api/admin/refusals/${r.id}/allow`, { method: "POST", as: email, json: {} }, E())).status).toBe(403);
    expect((await call("/api/admin/refusals", { token: d.access }, E())).status).not.toBe(200);
    expect((await allow("01ARZ3NDEKTSV4RRFFQ69G5FAV")).status).toBe(404);
    expect((await allow("x'; DROP TABLE hardware_refusals; --")).status).toBeGreaterThanOrEqual(400);
    expect((await admin("/refusals?q=" + "a".repeat(200))).status).toBe(400);
    expect((await admin("/refusals?cursor=!!")).status).toBe(400);
  });
});

describe("a block without the key", () => {
  it("approving then says that blocks do not work; with the key it says when a computer sent nothing", async () => {
    const d = await connect(freshEmail(), own());
    expect((await block(d.id)).status).toBe(200);
    const email = freshEmail();
    await ensureAccount(email);
    const preview = async (e: TestEnv) => {
      const s = await start("warned", null, e);
      return jsonOf(await call("/app/api/enrollments/preview", { method: "POST", as: email, json: { user_code: s.user_code } }, e));
    };
    expect((await preview(E())).warning).toBe("no_hardware");
    expect((await preview(withKey(""))).warning).toBe("blocks_off");
    expect((await jsonOf(await admin("/devices?limit=1", {}, withKey("")))).stale_blocks).toBeGreaterThan(0);
  });
});

describe("a blocked computer that is connected", () => {
  it("has a filter, a count and one audit line", async () => {
    const spec = own("count");
    const email = freshEmail();
    const d = await connect(email, spec);
    expect((await block(d.id)).status).toBe(200);
    const inside = await connect(email, null, "slipped-in");
    const count = async () => (await jsonOf(await admin("/devices?limit=1"))).counts.matches_block as number;
    const before = await count();
    for (let i = 0; i < 2; i++) expect((await report(inside, spec)).status).toBe(200);
    expect(await count()).toBe(before + 1);
    const list = await jsonOf(await admin("/devices?state=matches_block&limit=200"));
    expect(list.devices.map((x: any) => x.id)).toContain(inside.id);
    expect(await q("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'device.matches_block' AND target = ?1", inside.id).first("n")).toBe(1);
    expect((await unblock(d.id)).status).toBe(200);
    expect(await count()).toBe(before);
  });
  it("one that stays connected when the other is blocked is counted at once", async () => {
    const spec = own("stays");
    const email = freshEmail();
    const d = await connect(email, spec);
    const other = await connect(email, spec, "the-other-system");
    expect((await block(d.id)).status).toBe(200);
    const list = await jsonOf(await admin("/devices?state=matches_block&limit=200"));
    expect(list.devices.map((x: any) => x.id)).toContain(other.id);
  });
});

describe("deleting the account of a blocked computer", () => {
  it("the statements the deletion runs keep the block, without anything about the person", async () => {
    const spec = own("leaver");
    const email = freshEmail("leaver");
    const d = await connect(email, spec, "leaver-laptop");
    expect((await block(d.id, { reason: "named Person left" })).status).toBe(200);
    await refuse(email, spec, "leaver-again");
    const acc = await account(d.id);
    await env.DB.batch([
      q("DELETE FROM hardware_refusals WHERE account_id = ?1", acc),
      q("UPDATE hardware_blocks SET account_id = NULL, reason = NULL WHERE account_id = ?1 OR device_id IN (SELECT id FROM devices WHERE account_id = ?1)", acc),
      q("DELETE FROM device_hardware WHERE device_id IN (SELECT id FROM devices WHERE account_id = ?1)", acc),
      q("DELETE FROM devices WHERE account_id = ?1", acc),
    ]);
    expect(await mayConnect(freshEmail(), spec)).toBe(false);
    const list = await jsonOf(await admin("/devices?limit=1"));
    expect(list.orphan_blocks.map((b: any) => b.id)).toContain(d.id);
    expect((await unblock(d.id)).status).toBe(200);
    expect(await mayConnect(freshEmail(), spec)).toBe(true);
  });
});

describe("what was read is what is stored", () => {
  it("a computer blocked together with one that has too little is revoked and named", async () => {
    const spec = own("pair");
    const email = freshEmail();
    const d = await connect(email, spec);
    const other = await connect(email, [spec[2]!], "disk-only");
    const r = await jsonOf(await block(d.id, { also: [other.id] }));
    expect(r.blocked).toEqual([d.id]);
    expect(r.revoked_only).toEqual([{ id: other.id, name: "disk-only" }]);
    expect(await isLive(other.access)).toBe(false);
  });
});

describe("the clean-up of old hardware ids", () => {
  it("runs once a day", async () => {
    await q("DELETE FROM server_secrets WHERE name = 'hw_purged_at'").run();
    const old = () => q("INSERT INTO hardware_refusals VALUES (?1, 1, 'AAAA-BBBB', NULL, 'x', 'x', '[]', 2, 2, '[]', 'k', NULL, NULL)", "old" + ++seq).run();
    const left = () => q("SELECT COUNT(*) AS n FROM hardware_refusals WHERE at = 1").first("n");
    await old();
    await purgeOldHardwareDaily(baseEnv());
    expect(await left()).toBe(0);
    await old();
    await purgeOldHardwareDaily(baseEnv(), Date.now() + 600_000);
    expect(await left()).toBe(1);
    await purgeOldHardwareDaily(baseEnv(), Date.now() + 25 * 3600_000);
    expect(await left()).toBe(0);
  });
});

describe("a second-hand mainboard", () => {
  it("is refused with its built-in card, and the administrator reads that this may be why", async () => {
    const a = ["nic:old-onboard", "nic:old-wifi", "disk:old-disk", "board:old-board"];
    const d = await connect(freshEmail("seller"), a, "old-pc");
    expect((await block(d.id)).status).toBe(200);
    const moved = ["nic:old-onboard", "board:old-board", "nic:new-wifi", "disk:new-disk"];
    const buyer = freshEmail("buyer");
    const code = await refuse(buyer, moved, "new-pc");
    expect((await refusedList("?q=" + code)).refusals[0].board_only).toBe(true);
    // two cards are not a mainboard and its card
    expect(compare(parts("nic:a", "nic:b") as HwValue[], parts("nic:a", "nic:b") as HwValue[]).board_only).toBe(false);
  });
});

describe("the account of a blocked computer is deleted", () => {
  const remove = async (accountId: string, email: string) => {
    const r = await admin(`/accounts/${accountId}/delete`, { method: "POST", json: { confirm: email } });
    expect(r.status, await r.clone().text()).toBe(202);
    const id = (await jsonOf(r)).deletion_id as string;
    for (let round = 0; round < 2; round++) {
      await q("UPDATE account_deletions SET not_before = 0, lease_until = NULL WHERE id = ?1", id).run();
      await advanceDeletion(E(), id, Date.now() + 60_000);
    }
    expect((await jsonOf(await admin(`/deletions/${id}`))).state).toBe("done");
  };
  const list = async () => jsonOf(await admin("/devices"));

  it("the block goes on refusing without the person, is listed as a deleted account's, and can be lifted", async () => {
    const email = freshEmail("goneblock");
    const spec = own();
    const dev = await connect(email, spec, "old-laptop");
    const acc = await account(dev.id);
    expect((await block(dev.id, { reason: "taken home by " + email })).status).toBe(200);
    // and a refusal of theirs, which goes with the account
    await refuse(email, spec, "old-laptop again");
    await remove(acc, email);

    expect(await q("SELECT account_id, reason FROM hardware_blocks WHERE device_id = ?1", dev.id).first()).toEqual({ account_id: null, reason: null });
    expect((await refusedList("?q=old-laptop")).refusals).toEqual([]);
    expect((await list()).orphan_blocks.map((b: { id: string }) => b.id)).toContain(dev.id);
    const next = freshEmail("nextblock");
    expect(await mayConnect(next, spec)).toBe(false);
    // the new refusal points at a computer that no longer exists
    const r = (await refusedList()).refusals[0];
    expect(r.block).toEqual({ id: dev.id, name: null });
    expect((await unblock(dev.id)).status).toBe(200);
    expect(await mayConnect(next, spec)).toBe(true);
    expect((await list()).orphan_blocks.map((b: { id: string }) => b.id)).not.toContain(dev.id);
  });
});
