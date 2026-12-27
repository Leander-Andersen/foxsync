// DESIGN section 95: nothing of the account stays, and nothing brings it back.
import { env } from "cloudflare:workers";
import { describe, expect, it, vi } from "vitest";
import { advanceDeletion, runDeletions } from "../../src/accountDelete";
import { ulid } from "../../src/util";
import { ADMIN, PUBKEY, WRAPPED, call, enrollDevice, ensureAccount, ensureKey, freshEmail, jsonOf, newProfile, randHex } from "./helpers";
import { A, begin, commit, count, del, due, go, inR2, naming, put, q, run, state, whole } from "./account-delete-util";

const at = (acc: string, email: string) => call(`${A}/accounts/${acc}/identities`, { method: "POST", as: ADMIN, json: { email } });
const off = (acc: string, email: string) => call(`${A}/accounts/${acc}/identities/${encodeURIComponent(email)}`, { method: "DELETE", as: ADMIN });

describe("what stays", () => {
  it("nothing of an address the account had before", async () => {
    const now = freshEmail("now"), old = freshEmail("former");
    const acc = await ensureAccount(old, "P");
    await call("/app/api/account", { method: "PATCH", as: old, json: { name: "Renamed" } });
    expect((await at(acc, now)).status).toBe(201);
    expect((await off(acc, old)).status).toBe(200);
    await whole(await begin(acc, now));
    expect(await naming([old, now])).toEqual([]);
  });

  it("no id of the account in the details of older lines", async () => {
    const email = freshEmail("det");
    const dev = await enrollDevice("pc", email);
    const acc = await ensureAccount(email);
    await ensureKey(dev);
    // through the routes: rules for this account
    const g = await jsonOf(await call(`${A}/retention`, { as: ADMIN }));
    const def = { ...g.default.rules, limit_bytes: g.default.limit_bytes };
    const r = await call(`${A}/retention`, { method: "PUT", as: ADMIN, json: { default: def, overrides: { [acc]: { keep_last: 7, keep_hourly: null, keep_daily: null, keep_weekly: null, keep_monthly: null, keep_yearly: null, limit_bytes: null } } } });
    expect([r.status, await jsonOf(r)]).toEqual([200, expect.objectContaining({ ok: true })]);
    // the line of a key that a start over removed since (keys.ts writes {account})
    await run("INSERT INTO audit_log (id, at, actor_email, action, target, detail) VALUES (?1, 5, 'device:x', 'key.self_register', ?2, ?3)", ulid(), ulid(), JSON.stringify({ account: acc }));
    await whole(await begin(acc, email));
    expect(await naming([acc, dev.deviceId])).toEqual([]);
  });

  it("no file when R2 fails while the profiles are removed (files older than a day)", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const email = freshEmail("r2");
    const dev = await enrollDevice("pc", email);
    const acc = await ensureAccount(email);
    const pid = await newProfile(dev, "p");
    const b = await put(dev);
    const c = await commit(dev, pid, null, [b]);
    await run("UPDATE blobs SET created_at = 1, last_seen_at = 1 WHERE id IN (?1, ?2)", b, c.manifest);
    const id = await begin(acc, email);
    const spy = vi.spyOn(env.BLOBS, "delete").mockRejectedValueOnce(new Error("R2 down"));
    await go(id);
    spy.mockRestore();
    expect((await state(id)).state).toBe("failed");
    for (let i = 0; i < 3; i++) { await due(id); await runDeletions(env as any, Date.now() + 60_000); }
    expect((await state(id)).state).toBe("done");
    vi.restoreAllMocks();
    expect(await inR2([b, c.manifest])).toBe(0);
  });

  it("an R2 failure is shown, holds nothing against a new upload, and nothing is done before the files are gone", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const email = freshEmail("r2b");
    const dev = await enrollDevice("pc", email);
    const acc = await ensureAccount(email);
    const data = crypto.getRandomValues(new Uint8Array(64)), b = randHex();
    await put(dev, b, data);
    const c = await commit(dev, await newProfile(dev, "p"), null, [b]);
    await run("UPDATE blobs SET created_at = 1, last_seen_at = 1 WHERE id IN (?1, ?2)", b, c.manifest);
    const id = await begin(acc, email);
    const spy = vi.spyOn(env.BLOBS, "delete").mockRejectedValue(new Error("R2 down"));
    await go(id);
    const st = await jsonOf(await call(`${A}/deletions/${id}`, { as: ADMIN }));
    expect(st).toMatchObject({ state: "failed", step: "blobs", error_code: "storage_unavailable", tries: 1, files_waiting: 2 });
    expect(st.retry_at).toBeGreaterThan(Date.now());
    // the person is back and their computer sends the same file while this waits
    const d2 = await enrollDevice("pc", email);
    expect((await call(`/api/blobs/${b}`, { method: "PUT", token: d2.access, body: data })).status).toBeLessThan(300);
    spy.mockRestore();
    await due(id);
    await runDeletions(env as any, Date.now() + 60_000);
    expect((await state(id)).step).toBe("sweep");
    expect(await inR2([c.manifest])).toBe(0);
    expect((await call(`/api/blobs/${b}`, { token: d2.access })).status).toBe(200);
    vi.restoreAllMocks();
  });

  it("a runner that lost its lease writes nothing back into a finished note", async () => {
    const email = freshEmail("stale");
    const dev = await enrollDevice("pc", email);
    const acc = await ensureAccount(email);
    await newProfile(dev, "p");
    const id = await begin(acc, email);
    // the slow runner hangs before its first write of the ids
    let free!: () => void;
    const gate = new Promise<void>((r) => (free = r));
    const slow = new Proxy(env, {
      get: (t, k) => k !== "DB" ? Reflect.get(t, k) : {
        batch: (s: any) => env.DB.batch(s),
        prepare: (sql: string) => {
          const s = env.DB.prepare(sql);
          return !/SET ids/.test(sql) ? s : { bind: (...v: unknown[]) => ({ run: async () => { await gate; return s.bind(...v).run(); } }) };
        },
      },
    });
    const p = advanceDeletion(slow as any, id, Date.now() + 60_000);
    await new Promise((r) => setTimeout(r, 300));
    await due(id); // the lease ran out
    await go(id);
    await due(id);
    await go(id);
    expect((await state(id)).state).toBe("done");
    free();
    await p;
    const s = await state(id);
    expect({ state: s.state, ids: s.ids, emails: s.emails }).toEqual({ state: "done", ids: null, emails: null });
    expect(await naming([acc, dev.deviceId])).toEqual([]);
  });

  it("an administrator's own request under way leaves no address", async () => {
    const email = freshEmail("busyadmin");
    const acc = await ensureAccount(email);
    await run("INSERT INTO admins (email, added_by, added_at) VALUES (?1, 'x', 1)", email);
    // the head of the request is in, its body comes slowly
    const enc = new TextEncoder();
    let ctl!: ReadableStreamDefaultController;
    const body = new ReadableStream({ start: (c) => { ctl = c; c.enqueue(enc.encode('{"email":')); } });
    const pending = call(`${A}/admins`, { method: "POST", as: email, body, duplex: "half", headers: { "content-type": "application/json" } } as any);
    await new Promise((r) => setTimeout(r, 200));
    const id = await begin(acc, email);
    ctl.enqueue(enc.encode(`"${email}"}`));
    ctl.close();
    const st = (await pending).status;
    await whole(id);
    expect(st).toBe(403);
    expect(await count("SELECT COUNT(*) AS n FROM admins WHERE email = ?1", email)).toBe(0);
    const list = await call(`${A}/accounts`, { as: email });
    const other = await ensureAccount(freshEmail("victim"));
    expect([list.status, (await call(`${A}/accounts/${other}/disable`, { method: "POST", as: email })).status]).toEqual([403, 403]);
    expect(await naming([email])).toEqual([]);
  });
});

describe("what comes back", () => {
  it("at every step a computer's token, refresh, upload, commit, key, code and approval are refused", async () => {
    const email = freshEmail("steps");
    const dev = await enrollDevice("pc", email);
    const acc = await ensureAccount(email);
    const pid = await newProfile(dev, "p");
    const c = await commit(dev, pid, null, [await put(dev)]);
    // a computer that waits: approved, not yet fetched; and one that only has its code
    const start = async (name: string) => jsonOf(await call("/api/enroll/start", { method: "POST", json: { name, pubkey: PUBKEY } }));
    const approved = await start("waiting"), open = await start("open");
    expect((await call("/app/api/enrollments/approve", { method: "POST", as: email, json: { user_code: approved.user_code } })).status).toBe(200);
    const id = await begin(acc, email);
    const probe = async (when: string) => {
      const s = async (p: Promise<Response>) => (await p).status;
      const got = {
        me: await s(call("/api/me", { token: dev.access })),
        token: await s(call("/api/token", { method: "POST", json: { refresh_token: dev.refresh } })),
        put: await s(call(`/api/blobs/${randHex()}`, { method: "PUT", token: dev.access, body: new Uint8Array(8) })),
        get: await s(call(`/api/blobs/${c.manifest}`, { token: dev.access })),
        commit: await s(call(`/api/profiles/${pid}/layers/common/commits`, { method: "POST", token: dev.access, json: { base: c.id, manifest_blob: c.manifest, size: 1, blobs: [] } })),
        key: await s(call("/api/keys", { method: "POST", token: dev.access, json: { key_id: ulid(), wrapped: WRAPPED } })),
        profile: await s(call("/api/profiles", { method: "POST", token: dev.access, json: { name: "x" } })),
        approve: await s(call("/app/api/enrollments/approve", { method: "POST", as: email, json: { user_code: open.user_code } })),
        site: (await jsonOf(await call("/app/api/session", { as: email }))).account,
      };
      const poll = await call("/api/enroll/poll", { method: "POST", json: { device_code: approved.device_code } });
      expect([when, ...Object.values(got).slice(0, 7)]).toEqual([when, 401, 401, 401, 401, 401, 401, 401]);
      expect([401, 403, 404]).toContain(got.approve);
      expect(got.site).toBeNull();
      expect(poll.status).toBeGreaterThanOrEqual(400);
      return poll.status;
    };
    const polls = [await probe("lock")];
    for (let i = 0; i < 12; i++) {
      await advanceDeletion(env as any, id, Date.now() + 60_000, { steps: 1, chunk: 1 });
      polls.push(await probe("slice " + i + " " + (await state(id)).step));
    }
    await due(id); await go(id); await probe("done");
    expect((await state(id)).state).toBe("done");
    expect(await naming([acc, dev.deviceId, pid, c.id])).toEqual([]);
  });

  it("a new account of the same address made at every step keeps everything", async () => {
    for (let n = 0; n < 6; n++) {
      const email = freshEmail("again");
      const dev = await enrollDevice("pc", email);
      const acc = await ensureAccount(email);
      const data = crypto.getRandomValues(new Uint8Array(64)), same = randHex();
      await put(dev, same, data);
      await commit(dev, await newProfile(dev, "p"), null, [same]);
      const id = await begin(acc, email);
      for (let i = 0; i < n; i++) await advanceDeletion(env as any, id, Date.now() + 60_000, { steps: 1, chunk: 1 });
      const d2 = await enrollDevice("pc", email);
      const pid = await newProfile(d2, "p");
      // the computer sends the same files again (the names come from the content)
      let c: any = null;
      for (let i = 0; i < 3 && !c; i++) { const r = await call(`/api/blobs/${same}`, { method: "PUT", token: d2.access, body: data }); if (r.status < 300) c = await commit(d2, pid, null, [same]); else { expect(r.status).toBe(503); await run("UPDATE blobs SET finish_until = 0 WHERE finisher IS NOT NULL"); await go(id); } }
      expect(c).toBeTruthy();
      const mine = async () => (await naming([d2.deviceId, pid, c.id, email])).filter((l) => !/^(account_deletions|audit_log) /.test(l)).map((l) => l.replace(/"last_seen_at":\d+/, ""));
      const before = (await mine()).filter((l) => !l.includes(acc));
      await whole(id).catch(async () => { await due(id); await go(id); });
      expect((await state(id)).state).toBe("done");
      expect(await mine()).toEqual(before);
      expect(await inR2([same, c.manifest])).toBe(2);
      expect((await call("/api/me", { token: d2.access })).status).toBe(200);
      expect(await count("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'signup.approve' AND target = ?1", email)).toBe(1);
    }
  }, 120_000);
});

describe("who may start it", () => {
  it("two administrators delete each other at the same moment: one stays", async () => {
    for (let i = 0; i < 8; i++) {
      const [e1, e2] = [freshEmail("ad"), freshEmail("ad")];
      const [a1, a2] = [await ensureAccount(e1), await ensureAccount(e2)];
      for (const e of [e1, e2]) await run("INSERT INTO admins (email, added_by, added_at) VALUES (?1, 'x', 1)", e);
      const [r1, r2] = await Promise.all([del(a2, e2, e1), del(a1, e1, e2)]);
      expect([r1.status, r2.status].filter((s) => s === 202)).toHaveLength(1);
      expect(await count("SELECT COUNT(*) AS n FROM admins WHERE email IN (?1, ?2)", e1, e2)).toBe(1);
    }
  });

  it("oddly written confirmations", async () => {
    const email = freshEmail("typed");
    const acc = await ensureAccount(email);
    for (const c of ["", " ", email + "\u200b", "\u200b" + email, email.replace("@", "\uff20"), email.replace("e", "\u0435"), email.replace("@", " @"), "%", "*", email + "," + email, email + "\u0000", ADMIN]) {
      const r = await del(acc, c);
      expect([JSON.stringify(c), r.status]).toEqual([JSON.stringify(c), 409]);
    }
    for (const c of [null, 1, true, [email], { email }]) expect((await del(acc, c)).status).toBe(400);
    expect((await del(acc, "\n\u00a0" + email.toUpperCase() + "\t")).status).toBe(202);
    // an account without an address whose name is only spaces cannot be deleted by an empty answer by mistake
    const blank = ulid();
    await run("INSERT INTO accounts (id, name, created_at) VALUES (?1, '  ', 1)", blank);
    expect((await del(blank, "")).status).toBe(409);
    // NFC / NFD
    const uni = ulid();
    await run("INSERT INTO accounts (id, name, created_at) VALUES (?1, ?2, 1)", uni, "Cafe\u0301");
    expect((await del(uni, "Caf\u00e9")).status).toBe(202);
  });

  it("another site, no origin, a form, a computer's token", async () => {
    const email = freshEmail("csrf");
    const dev = await enrollDevice("pc", email);
    const acc = await ensureAccount(email);
    const worker = (await import("../../src/index")).default;
    const url = `http://localhost${A}/accounts/${acc}/delete`;
    const body = JSON.stringify({ confirm: email });
    const send = async (headers: Record<string, string>, method = "POST", path = url) => (await worker.fetch(new Request(path, { method, headers: { "x-dev-email": ADMIN, ...headers }, body: method === "GET" ? undefined : body }), env as any)).status;
    expect(await send({ "content-type": "application/json" })).toBe(403);
    expect(await send({ "content-type": "application/json", origin: "null" })).toBe(403);
    expect(await send({ "content-type": "application/json", origin: "https://evil.example.org" })).toBe(403);
    expect(await send({ "content-type": "application/json", "sec-fetch-site": "same-site", origin: "http://localhost" })).toBe(403);
    expect(await send({ "content-type": "text/plain", "sec-fetch-site": "cross-site" })).toBe(403);
    expect([403, 415]).toContain(await send({ "content-type": "text/plain", origin: "http://localhost" }));
    expect([403, 404, 405]).toContain(await send({}, "GET"));
    expect((await call(`${A}/accounts/${acc}/delete`, { method: "POST", as: email, token: dev.access, json: { confirm: email } })).status).toBe(403);
    expect(await count("SELECT COUNT(*) AS n FROM account_deletions WHERE account_id = ?1", acc)).toBe(0);
  });
});

it("five deletions that keep failing do not hold up the others", async () => {
  vi.spyOn(console, "error").mockImplementation(() => {});
  await run("UPDATE account_deletions SET state = 'done' WHERE state != 'done'");
  const bad: string[] = [];
  for (let i = 0; i < 5; i++) {
    const e = freshEmail("stuck");
    const id = await begin(await ensureAccount(e), e);
    await run("UPDATE account_deletions SET requested_at = ?2, ids = '{' WHERE id = ?1", id, i + 1); // fails every time
    bad.push(id);
  }
  const e = freshEmail("fine");
  const id = await begin(await ensureAccount(e), e);
  for (let i = 0; i < 4; i++) await runDeletions(env as any, Date.now() + 60_000).catch(() => {});
  const s = (await state(id)).step;
  const shown = await jsonOf(await call(`${A}/deletions/${bad[0]}`, { as: ADMIN }));
  expect(shown).toMatchObject({ state: "failed", error_code: "internal", tries: 1 });
  // each failure in a row waits longer
  const wait = async () => (await state(bad[0]!)).next_at - Date.now();
  const first = await wait();
  await due(bad[0]!);
  await go(bad[0]!);
  expect(await wait()).toBeGreaterThan(first * 1.5);
  await run("UPDATE account_deletions SET state = 'done' WHERE requested_at < 10");
  vi.restoreAllMocks();
  expect(s).toBe("sweep");
});
