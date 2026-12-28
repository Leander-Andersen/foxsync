import { env } from "cloudflare:workers";
import { beforeEach, describe, expect, it } from "vitest";
import worker from "../../src/index";
import { cleanup, diagDB, forgetAccount, KEEP_MS } from "../../src/diag/store";
import { begin, due, go, state as deletion, whole } from "./account-delete-util";
import { ADMIN, ORIGIN, PUBKEY, baseEnv, call, ensureAccount, enrollDevice, freshEmail, jsonOf, type Dev } from "./helpers";

const event = (over: Record<string, unknown> = {}) => ({
  time: Math.floor(Date.now() / 1000), version: "0.12.0-b.7", os: "linux", os_version: "7.0.14", arch: "amd64", browser: "firefox", step: "push", code: "offline", count: 3, ...over,
});

const state = async (d: Dev) => jsonOf(await call("/api/diag", { token: d.access }));
const choose = (d: Dev, on: boolean) => call("/api/diag/choice", { method: "PUT", token: d.access, json: { on } });
const send = async (d: Dev, events: unknown, answered?: number) =>
  call("/api/diag/events", { method: "POST", token: d.access, json: { answered: answered ?? (await state(d)).answered, events } });
const admin = async (query = "") => jsonOf(await call("/app/api/admin/diag" + query, { as: ADMIN }));
const stored = async () => (await env.DIAG_DB!.prepare("SELECT * FROM diag_events").all()).results;
const device = () => enrollDevice(undefined, freshEmail("diag"));

beforeEach(async () => {
  const db = (await diagDB(baseEnv()))!;
  await db.batch([db.prepare("DELETE FROM diag_events"), db.prepare("DELETE FROM diag_choices"), db.prepare("DELETE FROM diag_usage"), db.prepare("DELETE FROM diag_meta WHERE k = 'server_on'")]);
});

describe("diagnostics", () => {
  it("answers 404 and changes nothing without the binding", async () => {
    const d = await device();
    const bare = new Proxy(baseEnv(), { get: (t, k) => (k === "DIAG_DB" ? undefined : Reflect.get(t, k)) });
    for (const path of ["/api/diag", "/api/diag/events"]) {
      const r = await call(path, { method: path.endsWith("events") ? "POST" : "GET", token: d.access, ...(path.endsWith("events") ? { json: { events: [event()] } } : {}) }, bare);
      expect(r.status).toBe(404);
    }
    expect((await call("/app/api/admin/diag", { as: ADMIN }, bare)).status).toBe(404);
    // the website learns it from its configuration, without asking a route that would answer 404
    expect((await jsonOf(await call("/app/ui-config.json", {}, bare))).diag).toBe(false);
    expect((await jsonOf(await call("/app/ui-config.json"))).diag).toBe(true);
    // removing a computer still works
    expect((await call("/api/devices/me", { method: "DELETE", token: d.access }, bare)).status).toBe(200);
  });

  it("stores nothing before a yes, after a no and with the server switch off", async () => {
    const d = await device();
    expect((await state(d)).choice).toBe(null);
    expect((await send(d, [event()])).status).toBe(409);
    expect((await choose(d, false)).status).toBe(200);
    expect((await send(d, [event()])).status).toBe(409);
    await choose(d, true);
    expect((await send(d, [event()])).status).toBe(200);
    expect(await stored()).toHaveLength(1);
    expect((await call("/app/api/admin/diag", { method: "PUT", as: ADMIN, json: { on: false } })).status).toBe(200);
    expect((await state(d)).server_on).toBe(false);
    expect((await send(d, [event()])).status).toBe(409);
    expect(await stored()).toHaveLength(1);
    // saying no deletes what the account had sent
    await choose(d, false);
    expect(await stored()).toHaveLength(0);
  });

  it("keeps only listed fields and values", async () => {
    const d = await device();
    await choose(d, true);
    const secret = "open /home/alice/secret: see https://example.org/x at 203.0.113.9";
    const r = await send(d, [
      event({ message: secret, profile: secret, code: secret, kind: secret, browser: secret, os: secret, os_version: secret, arch: secret, account_id: "x", device_id: "y", bytes: 123456789, count: -4, files: "many" }),
      event({ step: secret }),
      event({ version: secret }),
      event({ time: secret }),
      secret,
      null,
      [event()],
    ]);
    expect(await jsonOf(r)).toEqual({ stored: 1 });
    const rows = await stored();
    expect(JSON.stringify(rows)).not.toContain("alice");
    expect(rows[0]).toMatchObject({ device_id: d.deviceId, code: "other", kind: "", browser: "none", os: "other", os_version: "0", bytes: 120000000, count: 1, files: 0 });
    expect(rows[0]!.account_id).not.toBe("x");
  });

  it("refuses bad bodies and limits each computer", async () => {
    const d = await device();
    await choose(d, true);
    for (const events of [undefined, "x", [], Array.from({ length: 51 }, () => event())]) expect((await send(d, events)).status).toBe(400);
    expect((await send(d, [event({ pad: "x".repeat(40_000) })])).status).toBe(413);
    expect((await worker.fetch(new Request(ORIGIN + "/api/diag/events", { method: "POST", headers: { authorization: "Bearer " + d.access, "content-type": "application/json" }, body: "{" }), baseEnv())).status).toBe(400);
    expect((await send({ ...d, access: "fsa_" + "A".repeat(43) }, [event()])).status).toBe(401);
    const batch = Array.from({ length: 50 }, () => event());
    for (let i = 0; i < 10; i++) expect((await send(d, batch)).status).toBe(200);
    expect((await send(d, [event()])).status).toBe(429);
  });

  it("shows events to administrators only, with names looked up", async () => {
    const d = await enrollDevice("DESKTOP", freshEmail("diag"));
    const other = await device();
    await choose(d, true);
    await choose(other, true);
    await send(d, [event(), event({ code: "disk_full", step: "apply" })]);
    await send(other, [event({ version: "0.12.0", count: 2 })]);
    expect((await call("/app/api/admin/diag", { as: d.email })).status).toBe(403);
    expect((await call("/app/api/admin/diag", { method: "PUT", as: d.email, json: { on: false } })).status).toBe(403);
    expect((await call("/app/api/admin/diag", { token: d.access })).status).toBe(403);
    // the computers' routes hand out no events at all
    expect(Object.keys(await state(other)).sort()).toEqual(["account", "answered", "choice", "detail_request", "detail_until", "level", "levels", "server_on"]);
    const all = await admin();
    const offline = all.groups.find((g: any) => g.code === "offline");
    expect(offline).toMatchObject({ step: "push", computers: 2, count: 5 });
    expect(offline.versions.sort()).toEqual(["0.12.0", "0.12.0-b.7"]);
    expect(all.events.map((e: any) => e.computer)).toContain("DESKTOP");
    expect((await admin("?computer=" + d.deviceId)).events).toHaveLength(2);
    expect((await admin("?version=0.12.0")).events).toHaveLength(1);
    expect((await admin("?code=disk_full")).groups).toHaveLength(1);
    expect((await call("/app/api/admin/diag?code=x%27", { as: ADMIN })).status).toBe(400);
  });

  it("asks once per account, on the website and on the computers", async () => {
    const d = await device();
    const r = await call("/app/api/diag/choice", { method: "PUT", as: d.email, json: { on: true } });
    expect(r.status).toBe(200);
    expect((await state(d)).choice).toBe("on");
    expect((await jsonOf(await call("/app/api/diag", { as: d.email }))).choice).toBe("on");
    expect((await call("/app/api/diag/choice", { method: "PUT", as: d.email, json: { on: "yes" } })).status).toBe(400);
  });

  it("forgets removed computers, merged and deleted accounts, and old events", async () => {
    const a = await device();
    const b = await device();
    const c = await device();
    for (const d of [a, b, c]) {
      await choose(d, true);
      await send(d, [event()]);
    }
    expect((await call("/api/devices/me", { method: "DELETE", token: a.access })).status).toBe(200);
    expect(await stored()).toHaveLength(2);
    // merged with the same answer: it stays; one no makes a no
    const idB = await ensureAccount(b.email);
    const idC = await ensureAccount(c.email);
    expect((await call(`/app/api/admin/accounts/${idB}/merge`, { method: "POST", as: ADMIN, json: { source: idC } })).status).toBe(200);
    expect((await state(b)).choice).toBe("on");
    expect(await stored()).toHaveLength(2);
    const e = await device();
    await choose(e, false);
    expect((await call(`/app/api/admin/accounts/${idB}/merge`, { method: "POST", as: ADMIN, json: { source: await ensureAccount(e.email) } })).status).toBe(200);
    expect((await state(b)).choice).toBe("off");
    expect(await stored()).toHaveLength(0);
    await choose(b, true);
    await send(b, [event()]);
    await send(b, [event({ code: "timeout" })]);
    await cleanup(baseEnv(), Date.now() + KEEP_MS - 60_000);
    expect(await stored()).toHaveLength(2);
    await forgetAccount(baseEnv(), idB);
    expect(await stored()).toHaveLength(0);
    await choose(b, true);
    await send(b, [event()]);
    await cleanup(baseEnv(), Date.now() + KEEP_MS + 60_000);
    expect(await stored()).toHaveLength(0);
  });

  it("keeps nothing of a deleted account, and tries again while its database fails", async () => {
    const d = await device();
    const other = await device();
    for (const x of [d, other]) {
      await choose(x, true);
      expect((await send(x, [event()])).status).toBe(200);
    }
    const acc = await ensureAccount(d.email);
    // of an account that was merged into this one earlier, left behind by a database that did not answer then
    const db = env.DIAG_DB!;
    await db.prepare("INSERT INTO diag_choices (account_id, answer, at, who) VALUES ('MERGEDBEFORE', 1, 1, '')").run();
    await env.DB.prepare("INSERT INTO audit_log (id, at, actor_email, action, target, detail) VALUES ('merged-before', 1, 'x', 'account.merge', ?1, ?2)")
      .bind(acc, JSON.stringify({ source: "MERGEDBEFORE" }))
      .run();
    const id = await begin(acc, d.email);
    const broken = new Proxy(baseEnv(), {
      get: (t, k) => (k === "DIAG_DB" ? { prepare: () => { throw new Error("D1_ERROR: unavailable"); }, batch: () => { throw new Error("D1_ERROR: unavailable"); } } : Reflect.get(t, k)),
    });
    await go(id, broken);
    expect(await deletion(id)).toMatchObject({ state: "failed", step: "rest", error_code: "diag_unavailable" });
    await due(id);
    await whole(id);
    const left = async (sql: string) => (await db.prepare(sql).all<{ x: string }>()).results.map((r) => r.x);
    const otherAcc = await ensureAccount(other.email);
    expect(await left("SELECT device_id AS x FROM diag_events")).toEqual([other.deviceId]);
    expect(await left("SELECT account_id AS x FROM diag_choices")).toEqual([otherAcc]);
    expect((await left("SELECT device_id AS x FROM diag_usage")).sort()).toEqual(["account:" + otherAcc, other.deviceId].sort());
  });

  it("a computer an administrator removes or blocks loses its reports", async () => {
    // blocking needs the server's secret and what the computer's hardware says
    const E = new Proxy(baseEnv(), { get: (t, k) => (k === "SETTINGS_KEY" ? btoa("k".repeat(32)) : Reflect.get(t, k)) });
    const connect = async (tag: string) => {
      const email = freshEmail("diag");
      await ensureAccount(email);
      const s = await jsonOf(await call("/api/enroll/start", { method: "POST", json: { name: tag, pubkey: PUBKEY } }, E));
      const parts = (["nic", "nic", "disk"] as const).map((kind, part) => ({ kind, part, hash: (tag + part).padEnd(64, "0") }));
      expect((await call("/api/enroll/hardware", { method: "POST", json: { device_code: s.device_code, virtual: false, parts } }, E)).status).toBe(200);
      expect((await call("/app/api/enrollments/approve", { method: "POST", as: email, json: { user_code: s.user_code } }, E)).status).toBe(200);
      const polled = await jsonOf(await call("/api/enroll/poll", { method: "POST", json: { device_code: s.device_code } }, E));
      const tok = await jsonOf(await call("/api/token", { method: "POST", json: { refresh_token: polled.refresh_token } }, E));
      return { email, deviceId: polled.device_id as string, access: tok.access_token as string } as Dev;
    };
    for (const [how, tag] of [["remove", "aa"], ["block", "bb"]] as const) {
      const d = await connect(tag);
      await choose(d, true);
      expect((await send(d, [event()])).status).toBe(200);
      expect(await stored()).toHaveLength(1);
      const r =
        how === "remove"
          ? await call(`/app/api/admin/devices/${d.deviceId}`, { method: "DELETE", as: ADMIN }, E)
          : await call(`/app/api/admin/devices/${d.deviceId}/block`, { method: "POST", as: ADMIN, json: { confirm_own: true } }, E);
      expect([how, r.status]).toEqual([how, 200]);
      expect(await stored()).toHaveLength(0);
    }
  });
});

describe("diagnostics levels", () => {
  const step = (over: Record<string, unknown> = {}) => ({
    time: Math.floor(Date.now() / 1000), version: "0.13.0-b.4", os: "linux", os_version: "7.0.14", arch: "amd64", browser: "brave", family: "chromium",
    layer: "common", step: "scan", result: "ok", code: "other", run: 7, seq: 1, found: { bookmarks: 200 }, duration_ms: 1234, ...over,
  });
  const detail = (d: Dev, on = true) => call("/api/diag/choice", { method: "PUT", token: d.access, json: { on, detailed: true } });
  const sendSteps = async (d: Dev, steps: unknown, answered?: number) =>
    call("/api/diag/steps", { method: "POST", token: d.access, json: { answered: answered ?? (await state(d)).answered, steps } });
  const steps = async () => (await env.DIAG_DB!.prepare("SELECT * FROM diag_steps").all()).results;
  const account = async (d: Dev) => (await env.DB.prepare("SELECT account_id FROM devices WHERE id = ?1").bind(d.deviceId).first<{ account_id: string }>())!.account_id;

  beforeEach(async () => {
    const db = (await diagDB(baseEnv()))!;
    await db.batch([db.prepare("DELETE FROM diag_steps"), db.prepare("DELETE FROM diag_detail"), db.prepare("DELETE FROM diag_requests")]);
  });

  it("holds detailed for 7 days, with a new mark for each change of level", async () => {
    const d = await device();
    await choose(d, true);
    const errors = await state(d);
    expect(errors).toMatchObject({ levels: true, level: "errors", detail_until: 0 });
    expect((await sendSteps(d, [step()])).status).toBe(409);
    await detail(d);
    const on = await state(d);
    expect(on.level).toBe("detailed");
    expect(on.answered).toBeGreaterThan(errors.answered);
    expect(on.detail_until - Date.now()).toBeGreaterThan(6.9 * 86_400_000);
    await detail(d); // renewed: the same mark
    expect((await state(d)).answered).toBe(on.answered);
    expect((await sendSteps(d, [step()])).status).toBe(200);
    await env.DIAG_DB!.prepare("UPDATE diag_detail SET until = 1").run();
    expect(await state(d)).toMatchObject({ choice: "on", level: "errors", detail_until: 0 });
    expect((await sendSteps(d, [step({ seq: 2 })])).status).toBe(409);
    // an older program's "on" is errors, and errors still go up
    await detail(d);
    await choose(d, true);
    expect((await state(d)).level).toBe("errors");
    expect((await send(d, [event()])).status).toBe(200);
    await choose(d, false);
    expect(await steps()).toHaveLength(0);
    expect(await stored()).toHaveLength(0);
  });

  it("keeps of a step only numbers and listed values", async () => {
    const d = await device();
    await detail(d);
    const secret = "https://example.org/alice/bookmarks.html";
    const r = await sendSteps(d, [
      step({
        message: secret, code: secret, browser: secret, family: secret, layer: secret, os: secret, os_version: secret, arch: secret, run: secret, bytes: secret,
        result: secret, found: { bookmarks: secret, [secret]: 3, files: 4 }, why: { [secret]: 1, excluded: 2 }, left_out: secret, uploaded: [secret],
      }),
      step({ step: secret }),
      step({ version: secret }),
      secret,
      null,
    ]);
    expect(await jsonOf(r)).toEqual({ stored: 1 });
    const [row] = await steps();
    expect(JSON.stringify(row)).not.toContain("alice");
    expect(JSON.parse(row!.data as string)).toEqual({ os: "other", os_version: "0", arch: "other", found: { files: 4 }, left_out: {}, uploaded: {}, written: {}, why: { excluded: 2 }, duration_ms: 1200 });
    // every field of what is shown is a number or a listed value (names are the administrator's own lookup)
    const view = await admin("?computer=" + d.deviceId);
    expect(view.steps).toHaveLength(1);
    expect(view.steps[0]).toMatchObject({ step: "scan", result: "failed", code: "other", browser: "none", family: "none", layer: "none", run: 0 });
  });

  it("caps steps per computer and day without touching errors", async () => {
    const d = await device();
    await detail(d);
    const fifty = () => Array.from({ length: 50 }, (_, i) => step({ seq: i }));
    for (let i = 0; i < 20; i++) expect((await sendSteps(d, fifty())).status).toBe(200);
    expect((await sendSteps(d, [step()])).status).toBe(429);
    expect((await send(d, [event()])).status).toBe(200);
    await cleanup(baseEnv(), Date.now() + KEEP_MS + 1000);
    expect(await steps()).toHaveLength(0);
  });

  it("lets an administrator ask and filter, never switch it on", async () => {
    const d = await device();
    await choose(d, true);
    const id = await account(d);
    const ask = (account_id: string, on = true) => call("/app/api/admin/diag/request", { method: "PUT", as: ADMIN, json: { account_id, ask: on } });
    expect((await ask(id)).status).toBe(200);
    expect((await state(d)).detail_request).toBeGreaterThan(0);
    expect((await state(d)).level).toBe("errors");
    const row = async () => (await admin()).accounts.find((a: { id: string }) => a.id === id);
    expect(await row()).toMatchObject({ level: "errors", me: false });
    expect((await row()).asked).toBeGreaterThan(0);
    // no: the answer stays
    await call("/api/diag/choice", { method: "PUT", token: d.access, json: { decline: true } });
    expect(await state(d)).toMatchObject({ level: "errors", detail_request: 0 });
    await ask(id);
    await detail(d);
    expect(await state(d)).toMatchObject({ level: "detailed", detail_request: 0 });
    await sendSteps(d, [step()]);
    expect((await admin("?level=detailed&step=scan")).steps).toHaveLength(1);
    expect((await admin("?level=errors")).steps).toHaveLength(0);
    expect((await admin("?account=" + id + "&since=60")).steps).toHaveLength(1);
    // the server's switch turns the steps off too
    await call("/app/api/admin/diag", { method: "PUT", as: ADMIN, json: { on: false } });
    expect((await sendSteps(d, [step({ seq: 2 })])).status).toBe(409);
    // the command line: an administrator's computer only
    expect((await call("/api/admin/diag", { token: d.access })).status).toBe(403);
    const boss = await enrollDevice(undefined, ADMIN);
    expect((await call("/api/admin/diag?since=60", { token: boss.access })).status).toBe(200);
    // deleting the account takes all of it
    await forgetAccount(baseEnv(), id);
    expect(await steps()).toHaveLength(0);
  });
});
