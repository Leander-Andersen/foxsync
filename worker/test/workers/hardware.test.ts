// Blocking computers (DESIGN section 99). Most of these are about what must NOT happen: a computer that only has
// something in common with a blocked one is never refused.
import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { compare, purgeOldHardware, regroup, type HwValue, type Kind } from "../../src/hardware";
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

describe("comparing two computers", () => {
  const v = (...spec: string[]) => parts(...spec) as HwValue[];
  it("needs two parts, not both disks", () => {
    const a = v("nic:a", "nic:b", "disk:c", "disk:d", "board:e");
    for (const [other, match] of [
      [["nic:a", "nic:b"], true],
      [["nic:a", "disk:c"], true],
      [["nic:a", "board:e"], true],
      [["disk:c", "board:e"], true],
      [["disk:c", "disk:d"], false],
      [["nic:a"], false],
      [["board:e"], false],
      [["disk:c"], false],
      [["nic:x", "nic:y", "disk:z"], false],
    ] as [string[], boolean][]) {
      expect(compare(a, v(...other)).match, other.join()).toBe(match);
    }
  });
  it("counts the two values of one disk or one mainboard as one part", () => {
    expect(compare(v("disk:s+disk-id:i", "nic:x"), v("disk:s+disk-id:i", "nic:y"))).toMatchObject({ shared: 1, match: false });
    expect(compare(v("board:b+system-uuid:u", "nic:x"), v("board:b+system-uuid:u", "nic:y"))).toMatchObject({ shared: 1, match: false });
    // one system reads more values than the other: still the same part
    expect(compare(v("disk:s+disk-id:i", "board:b+system-uuid:u"), v("disk-id:i", "system-uuid:u"))).toMatchObject({ shared: 2, match: true });
  });
  it("tells apart two parts that share a filler value but differ in another", () => {
    expect(compare(v("disk:FILL+disk-id:one", "nic:a"), v("disk:FILL+disk-id:two", "nic:a"))).toMatchObject({ shared: 1, match: false });
    expect(compare(v("board:FILL+system-uuid:one", "nic:a"), v("board:FILL+system-uuid:two", "nic:a"))).toMatchObject({ shared: 1, match: false });
  });
  it("makes one board of several, and one part of equal values", () => {
    const two = regroup(v("board:b", "system-uuid:u", "disk:d", "disk:d", "nic:n"));
    expect(new Set(two.map((x) => x.part)).size).toBe(3);
  });
});

describe("a block", () => {
  it("refuses the same computer again, also after a reinstall and in another account, and only that one", async () => {
    const email = freshEmail(), other = freshEmail();
    const mine = own();
    const d = await connect(email, mine);
    const bystander = await connect(email, own());
    const r = await block(d.id, { reason: "lost" });
    expect(r.status, await r.clone().text()).toBe(200);
    expect(await isLive(d.access)).toBe(false);
    expect(await isLive(bystander.access)).toBe(true);
    expect(await mayConnect(email, mine)).toBe(false);
    expect(await mayConnect(other, mine)).toBe(false);
    expect(await mayConnect(email, own())).toBe(true);
    expect((await unblock(d.id)).status).toBe(200);
    expect(await mayConnect(email, mine)).toBe(true);
    expect(await isLive(d.access)).toBe(false); // unblocking does not bring the old connection back
  });

  it("never refuses an innocent computer", async () => {
    const email = freshEmail();
    const blocked = ["nic:v-eth", "nic:v-wifi", "disk:v-disk+disk-id:v-id", "board:FILLER+system-uuid:v-uuid"];
    const d = await connect(email, blocked);
    expect((await block(d.id)).status).toBe(200);
    const innocent: Record<string, string[] | null> = {
      "one shared card (a dock the program did not recognise)": ["nic:v-eth", "nic:i1", "disk:i1"],
      "the disk moved into another computer": ["disk:v-disk+disk-id:v-id", "nic:i2", "nic:i3"],
      "a vendor's equal board serial": ["board:FILLER+system-uuid:i-uuid", "nic:i4", "disk:i4"],
      "equal board serial and disk serial of a vendor": ["board:FILLER+system-uuid:i-uuid2", "disk:v-disk+disk-id:i-id", "nic:i5"],
      "a virtual machine": [],
      "a client that sends nothing": null,
    };
    for (const [what, spec] of Object.entries(innocent)) expect(await mayConnect(email, spec), what).toBe(true);
    // the same computer is refused, on the other system with fewer readable values too
    expect(await mayConnect(email, ["nic:v-eth", "nic:v-wifi", "disk-id:v-id"])).toBe(false);
  });

  it("ignores a part that more than three accounts have", async () => {
    const shared = "disk:pool+disk-id:pool";
    const emails = [1, 2, 3, 4].map(() => freshEmail());
    const first = await connect(emails[0]!, [shared, "nic:p0", "nic:q0"]);
    for (let i = 1; i < 4; i++) await connect(emails[i]!, [shared, "nic:p" + i]);
    // the blocked computer's own cards still count, the passed-round disk does not
    expect((await block(first.id)).status).toBe(200);
    expect(await mayConnect(emails[1]!, [shared, "nic:p0"])).toBe(true);
    expect(await mayConnect(emails[1]!, ["nic:p0", "nic:q0"])).toBe(false);
  });

  it("is refused for a computer that a block could never recognise", async () => {
    const email = freshEmail();
    for (const [spec, code] of [
      [null, "no_hardware_id"],
      [[], "no_hardware_id"],
      [["nic:only" + ++seq], "too_few_parts"],
      [["disk:d1-" + ++seq, "disk:d2-" + seq], "too_few_parts"],
    ] as [string[] | null, string][]) {
      const d = await connect(email, spec);
      const r = await block(d.id);
      expect(r.status).toBe(409);
      expect((await jsonOf(r)).error).toBe(code);
      expect(await isLive(d.access)).toBe(true);
      expect((await detail(d.id)).blockable).toBe(code);
    }
  });

  it("lists the other computers with the same hardware and blocks the chosen ones only", async () => {
    const email = freshEmail(), other = freshEmail();
    const spec = own("dual");
    const linux = await connect(email, spec, "laptop");
    const windows = await connect(email, spec, "laptop-windows");
    const lodger = await connect(other, [spec[2]!, "nic:l1", "nic:l2"], "shared-disk");
    const stranger = await connect(other, own());
    const d = await detail(linux.id);
    expect(d.parts).toEqual({ nic: 2, disk: 1, board: 0 });
    expect(d.same.map((s: any) => [s.name, s.shared, s.of, s.match])).toEqual([["laptop-windows", 3, 3, true], ["shared-disk", 1, 3, false]]);
    // a computer that has nothing in common cannot be slipped in
    const bad = await block(linux.id, { also: [stranger.id] });
    expect((await jsonOf(bad)).error).toBe("not_same_hardware");
    expect(await isLive(linux.access)).toBe(true);
    expect((await block(linux.id, { also: [windows.id] })).status).toBe(200);
    expect(await isLive(windows.access)).toBe(false);
    expect(await isLive(lodger.access)).toBe(true);
    expect(await isLive(stranger.access)).toBe(true);
    // unblocking one of the two says that the other still stands in the way
    const u = await jsonOf(await unblock(linux.id));
    expect(u.still_blocked_by.map((x: any) => x.name)).toEqual(["laptop-windows"]);
    expect(await mayConnect(email, spec)).toBe(false);
    expect((await unblock(windows.id)).status).toBe(200);
    expect(await mayConnect(email, spec)).toBe(true);
  });

  it("does not cut off a connected computer by itself, but says that it looks the same", async () => {
    const email = freshEmail();
    const spec = own("later");
    const d = await connect(email, spec);
    const quiet = await connect(email, null, "older-agent");
    expect((await block(d.id)).status).toBe(200);
    const r = await call("/api/device/hardware", { method: "POST", token: quiet.access, json: { virtual: false, parts: parts(...spec) } }, E());
    expect(r.status).toBe(200);
    expect(await isLive(quiet.access)).toBe(true);
    expect((await detail(quiet.id)).matches_block).toBe(true);
    const list = await jsonOf(await admin("/devices?limit=200"));
    expect(list.devices.find((x: any) => x.id === quiet.id)).toMatchObject({ matches_block: true, blocked: false });
  });

  it("shows the computer that it is blocked: at the preview, at the poll, and never at its own hardware post", async () => {
    const email = freshEmail();
    const spec = own("told");
    const d = await connect(email, spec);
    expect((await block(d.id)).status).toBe(200);
    const s = await start("told-again", spec);
    const before = await call("/api/enroll/poll", { method: "POST", json: { device_code: s.device_code } }, E());
    expect((await jsonOf(before)).error).toBe("authorization_pending");
    const pv = await jsonOf(await call("/app/api/enrollments/preview", { method: "POST", as: email, json: { user_code: s.user_code } }, E()));
    expect(pv.blocked).toBe(true);
    const poll = await call("/api/enroll/poll", { method: "POST", json: { device_code: s.device_code } }, E());
    expect(poll.status).toBe(403);
    expect(await jsonOf(poll)).toEqual({ error: "denied", reason: "blocked" });
    expect((await approve(s, email)).status).toBe(404);
    expect(await q("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'enrollment.blocked' AND target = ?1", s.user_code).first("n")).toBe(1);
  });
});

describe("a block and a merge of accounts", () => {
  it("the block follows its computer into the other account and still refuses it", async () => {
    const spec = own();
    const gone = await connect("merge-hw-a@example.org", spec);
    await connect("merge-hw-b@example.org", own());
    expect((await block(gone.id)).status).toBe(200);
    const account = async (email: string) => (await q("SELECT account_id AS id FROM identities WHERE email = ?1", email).first<{ id: string }>())!.id;
    const source = await account("merge-hw-a@example.org");
    const target = await account("merge-hw-b@example.org");
    expect((await admin(`/accounts/${target}/merge`, { method: "POST", json: { source } })).status).toBe(200);
    expect((await q("SELECT account_id AS id FROM hardware_blocks WHERE device_id = ?1", gone.id).first<{ id: string }>())!.id).toBe(target);
    expect(await mayConnect("merge-hw-b@example.org", spec)).toBe(false);
  });
});

describe("who may do what", () => {
  it("only administrators list, block and unblock; nothing is done for anybody else", async () => {
    const email = freshEmail();
    const d = await connect(email, own());
    for (const [method, path] of [["GET", "/devices"], ["GET", `/devices/${d.id}`], ["POST", `/devices/${d.id}/block`], ["POST", `/devices/${d.id}/unblock`], ["DELETE", `/devices/${d.id}`]]) {
      const web = await call("/app/api/admin" + path, { method, as: email, ...(method === "POST" ? { json: {} } : {}) }, E());
      expect(web.status, path).toBe(403);
      const cli = await call("/api/admin" + path, { method, token: d.access, ...(method === "POST" ? { json: {} } : {}) }, E());
      expect(cli.status, path).toBe(403);
    }
    expect(await isLive(d.access)).toBe(true);
  });

  it("warns before cutting off what may be the computer in use", async () => {
    const mine = await connect(ADMIN, own("adm"), "admin-laptop");
    const second = await connect(ADMIN, ["nic:adm-eth", "nic:adm-wifi"], "admin-laptop-windows");
    const desk = await connect(ADMIN, own(), "admin-desktop");
    // the website cannot know which computer the browser is on: the caller's own account has to be confirmed
    const r = await admin(`/devices/${mine.id}/block`, { method: "POST", json: {} });
    expect((await jsonOf(r)).error).toBe("own_computer");
    // the CLI knows: itself and its other system are refused, whatever is sent
    const cli = (id: string, json: object = {}) => call(`/api/admin/devices/${id}/block`, { method: "POST", token: mine.access, json }, E());
    expect((await jsonOf(await cli(mine.id, { confirm_own: true }))).error).toBe("own_computer");
    expect((await jsonOf(await cli(second.id, { confirm_own: true }))).error).toBe("own_computer");
    expect(await isLive(mine.access)).toBe(true);
    expect((await cli(desk.id)).status).toBe(200);
  });

  it("answers, errors and the audit log carry no hash, not the sent one nor the stored one", async () => {
    const email = freshEmail();
    const spec = own("secret");
    const d = await connect(email, spec);
    const twin = await connect(email, spec);
    const stored = (await q("SELECT hash FROM device_hardware WHERE device_id = ?1", d.id).all<{ hash: string }>()).results.map((r) => r.hash);
    expect(stored).toHaveLength(3);
    for (const p of parts(...spec)) expect(stored).not.toContain(p.hash);
    const answers = [
      await (await admin("/devices?limit=200")).text(),
      await (await admin(`/devices/${d.id}`)).text(),
      await (await block(d.id, { also: [twin.id] })).text(),
      await (await admin(`/devices/${d.id}`)).text(),
      await (await admin("/audit?limit=200")).text(),
      await (await call("/app/api/devices", { as: email }, E())).text(),
      await (await call("/app/api/overview", { as: email }, E())).text(),
      await (await unblock(d.id)).text(),
    ].join("\n");
    for (const x of [...stored, ...parts(...spec).map((p) => p.hash)]) expect(answers).not.toContain(x);
  });

  it("tells the owner that an administrator blocked the computer", async () => {
    const email = freshEmail();
    const d = await connect(email, own());
    await block(d.id);
    for (const path of ["/app/api/devices", "/app/api/overview"]) {
      const r = await jsonOf(await call(path, { as: email }, E()));
      expect(r.devices.find((x: any) => x.id === d.id).blocked).toBe(true);
    }
    // an ordinary revoke of one's own computer blocks nothing
    const spec = own();
    const e = await connect(email, spec);
    expect((await call(`/app/api/devices/${e.id}`, { method: "DELETE", as: email }, E())).status).toBe(200);
    expect(await mayConnect(email, spec)).toBe(true);
  });
});

describe("the hardware routes", () => {
  it("take only a pending enrollment's own code, once, and add no rows", async () => {
    const email = freshEmail();
    await ensureAccount(email);
    const s = await start("once", own("first"));
    const post = (device_code: string, spec: string[]) => call("/api/enroll/hardware", { method: "POST", json: { device_code, virtual: false, parts: parts(...spec) } }, E());
    const row = () => q("SELECT hardware FROM enrollments WHERE user_code = ?1", s.user_code).first("hardware");
    const first = await row();
    expect((await post(s.device_code, own("second"))).status).toBe(200); // answered alike, ignored
    expect(await row()).toBe(first);
    expect((await post("fsd_" + "A".repeat(43), own())).status).toBe(404);
    expect((await post("nonsense", own())).status).toBe(400);
    expect((await approve(s, email)).status).toBe(200);
    expect((await post(s.device_code, own())).status).toBe(404);
    expect(await row()).toBeNull(); // moved to the computer
  });

  it("refuse hostile input", async () => {
    const s = await start("hostile", null);
    const good = { kind: "nic", part: 0, hash: h("x") };
    for (const body of [
      {},
      { virtual: "no", parts: [] },
      { virtual: false, parts: "x" },
      { virtual: false, parts: [null] },
      { virtual: false, parts: [{ ...good, kind: "cpu" }] },
      { virtual: false, parts: [{ ...good, part: -1 }] },
      { virtual: false, parts: [{ ...good, part: 1.5 }] },
      { virtual: false, parts: [{ ...good, hash: "' OR 1=1" }] },
      { virtual: false, parts: [good, { ...good, kind: "disk" }] },
      { virtual: false, parts: Array.from({ length: 49 }, () => good) },
      { virtual: false, parts: Array.from({ length: 13 }, (_, i) => ({ kind: "nic", part: i, hash: h("n" + i) })) },
    ]) {
      const r = await call("/api/enroll/hardware", { method: "POST", json: { device_code: s.device_code, ...body } }, E());
      expect(r.status, JSON.stringify(body).slice(0, 80)).toBe(400);
      expect(await r.text()).not.toContain("OR 1=1");
    }
    // what a virtual machine sends along is dropped
    await call("/api/enroll/hardware", { method: "POST", json: { device_code: s.device_code, virtual: true, parts: [good] } }, E());
    expect(JSON.parse((await q("SELECT hardware FROM enrollments WHERE user_code = ?1", s.user_code).first<string>("hardware"))!)).toMatchObject({ state: "virtual", values: [] });
  });

  it("give the salt to computers, and ask for what is missing", async () => {
    const email = freshEmail();
    const d = await connect(email, null);
    const me = async () => jsonOf(await call("/api/me", { token: d.access }, E()));
    const before = await me();
    expect(before.account.hw_salt).toMatch(/^[0-9a-f]{64}$/);
    expect(before.device.hw_missing).toBe(true);
    await call("/api/device/hardware", { method: "POST", token: d.access, json: { virtual: false, parts: parts(...own()) } }, E());
    expect((await me()).device.hw_missing).toBe(false);
    // another SETTINGS_KEY: the stored values match nothing, so the computer is asked again
    const other = await jsonOf(await call("/api/me", { token: d.access }, withKey(btoa("z".repeat(32)))));
    expect(other.device.hw_missing).toBe(true);
  });

  it("are deleted 90 days after a computer was revoked, while a block keeps its copy", async () => {
    const email = freshEmail();
    const spec = own("old");
    const d = await connect(email, spec);
    await block(d.id);
    await purgeOldHardware(baseEnv(), Date.now() + 89 * 86_400_000);
    const n = () => q("SELECT COUNT(*) AS n FROM device_hardware WHERE device_id = ?1", d.id).first("n");
    expect(await n()).toBe(3);
    await purgeOldHardware(baseEnv(), Date.now() + 91 * 86_400_000);
    expect(await n()).toBe(0);
    expect(await mayConnect(email, spec)).toBe(false);
    expect((await detail(d.id)).parts).toEqual({ nic: 2, disk: 1, board: 0 });
  });
});

describe("without a usable SETTINGS_KEY", () => {
  for (const [name, key, code] of [["without", "", "no_settings_key"], ["with a broken", "short", "invalid_settings_key"]] as const) {
    it(`${name} key computers connect and can be revoked, and blocking says what is missing`, async () => {
      const email = freshEmail();
      const e = withKey(key);
      const d = await connect(email, null, "nokey", e);
      const s = await start("nokey2", null, e);
      expect(s.hw_salt).toBeNull();
      expect((await jsonOf(await call("/api/me", { token: d.access }, e))).account.hw_salt).toBeNull();
      const r = await block(d.id, {}, e);
      expect(r.status).toBe(409);
      expect((await jsonOf(r)).error).toBe(code);
      expect((await jsonOf(await admin("/devices?limit=5", {}, e))).blocking).toBe(code);
      expect((await approve(s, email, e)).status).toBe(200);
      expect((await admin(`/devices/${d.id}`, { method: "DELETE", json: {} }, e)).status).toBe(200);
    });
  }
});

describe("the list", () => {
  it("searches, filters, sorts and pages", async () => {
    const email = freshEmail("paged");
    const account = await ensureAccount(email, "Påla Østby " + email);
    const made = [];
    for (const name of ["beta", "Alpha", "gamma", "Åse-pc", "delta"]) made.push(await connect(email, name === "beta" ? null : own(), name));
    await block(made[1]!.id);
    await call(`/app/api/devices/${made[2]!.id}`, { method: "DELETE", as: email }, E());
    const list = async (query: string) => jsonOf(await admin(`/devices?account=${account}&${query}`));
    for (const sort of ["seen", "name", "person"]) {
      const seen: string[] = [];
      let cursor = "";
      for (let i = 0; i < 6; i++) {
        const r = await list(`sort=${sort}&limit=2${cursor}`);
        expect(r.total).toBe(5);
        seen.push(...r.devices.map((x: any) => x.name));
        if (!r.next_cursor) break;
        cursor = "&cursor=" + r.next_cursor;
      }
      expect([...seen].sort()).toEqual(made.map((_, i) => ["beta", "Alpha", "gamma", "Åse-pc", "delta"][i]).sort());
      if (sort === "name") expect(seen.slice(0, 4)).toEqual(["Alpha", "beta", "delta", "gamma"]);
    }
    const names = async (query: string) => (await list("limit=50&sort=name&" + query)).devices.map((x: any) => x.name);
    expect(await names("state=blocked")).toEqual(["Alpha"]);
    expect(await names("state=revoked")).toEqual(["gamma"]);
    expect(await names("state=connected")).toEqual(["beta", "delta", "Åse-pc"]);
    expect(await names("hardware=none")).toEqual(["beta"]);
    expect(await names("q=" + encodeURIComponent("ÅSE østby"))).toEqual(["Åse-pc"]);
    expect(await names("q=%25")).toEqual([]);
    expect(await names("version=unknown")).toHaveLength(5);
    for (const bad of ["state=x", "sort=id", "cursor=eyJ9", "limit=x", "q=" + "a".repeat(101), "account=1"]) {
      expect((await admin("/devices?" + bad)).status, bad).toBe(400);
    }
  });
});
