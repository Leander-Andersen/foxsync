// DESIGN section 95: administrator rights around a deletion, and what is checked again at the write.
import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { attachIdentity, detachIdentity, mergeAccounts, setDisabled, setQuota } from "../../src/accountsAdmin";
import { addAdmin, removeAdmin } from "../../src/admins";
import type { UserCtx } from "../../src/auth";
import { approveSignup, denySignup } from "../../src/signups";
import { HttpError, ulid } from "../../src/util";
import { A, count, del, q, run } from "./account-delete-util";
import { ADMIN, call, ensureAccount, freshEmail, jsonOf } from "./helpers";

const e = env as unknown as Env;
/** What the route looked up before rights were taken away: still "an administrator". */
const stale = (email: string): UserCtx => ({ email, account: null, isAdmin: true, signup: "none" });
const post = (json: unknown) => new Request("http://localhost/", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(json) });
const code = (p: Promise<unknown>) => p.then(() => "done", (err) => (err instanceof HttpError ? err.code : String(err)));

describe("every write of an administrator looks again who is asking", () => {
  it("refuses one who is none any more", async () => {
    const gone = stale(freshEmail("was"));
    const acc = await ensureAccount(freshEmail("a")), other = await ensureAccount(freshEmail("b"));
    const [asks, extra, friend] = [freshEmail("asks"), freshEmail("extra"), freshEmail("friend")];
    await call("/app/api/signup", { method: "POST", as: asks });
    await run("INSERT INTO admins (email, added_by, added_at) VALUES (?1, 'x', 1)", friend);
    const writes: [string, () => Promise<unknown>][] = [
      ["add administrator", () => addAdmin(post({ email: extra }), e, gone)],
      ["remove administrator", () => removeAdmin(e, gone, friend)],
      ["attach", () => attachIdentity(post({ email: extra }), e, gone, acc)],
      ["detach", () => detachIdentity(e, gone, acc, extra)],
      ["merge", () => mergeAccounts(post({ source: other }), e, gone, acc)],
      ["disable", () => setDisabled(e, gone, acc, true)],
      ["limit", () => setQuota(post({ quota_bytes: null }), e, gone, acc)],
      ["approve", () => approveSignup(post({}), e, gone, asks)],
      ["deny", () => denySignup(e, gone, asks)],
    ];
    const got: string[] = [];
    for (const [name, write] of writes) got.push(`${name}: ${await code(write())}`);
    expect(got).toEqual(writes.map(([name]) => `${name}: forbidden`));
    expect(await count("SELECT COUNT(*) AS n FROM admins WHERE email IN (?1, ?2)", friend, extra)).toBe(1);
    expect(await count("SELECT COUNT(*) AS n FROM accounts WHERE id IN (?1, ?2) AND disabled_at IS NULL", acc, other)).toBe(2);
    expect(await count("SELECT COUNT(*) AS n FROM signup_requests WHERE email = ?1 AND status = 'pending'", asks)).toBe(1);
  });

  it("an address added to an account whose deletion began just now says so", async () => {
    const acc = await ensureAccount(freshEmail("late"));
    const DB = {
      prepare: (sql: string) => env.DB.prepare(sql),
      batch: async (l: D1PreparedStatement[]) => (await run("UPDATE accounts SET deleting_at = 1 WHERE id = ?1", acc), env.DB.batch(l)),
    };
    const during = new Proxy(env, { get: (t, k) => (k === "DB" ? DB : Reflect.get(t, k)) }) as unknown as Env;
    expect(await code(attachIdentity(post({ email: freshEmail("x") }), during, stale(ADMIN), acc))).toBe("account_deleting");
  });
});

describe("addresses and rights", () => {
  const at = (acc: string, email: string) => call(`${A}/accounts/${acc}/identities`, { method: "POST", as: ADMIN, json: { email } });
  const off = async (acc: string, email: string) => jsonOf(await call(`${A}/accounts/${acc}/identities/${encodeURIComponent(email)}`, { method: "DELETE", as: ADMIN }));

  it("taking an administrator's address off an account says that the rights stay", async () => {
    const [first, plain, admin] = [freshEmail("first"), freshEmail("plain"), freshEmail("adm")];
    const acc = await ensureAccount(first);
    await at(acc, plain);
    await at(acc, admin);
    await run("INSERT INTO admins (email, added_by, added_at) VALUES (?1, 'x', 1)", admin);
    expect(await off(acc, plain)).toEqual({ ok: true, still_admin: false, login_list: "no_list" });
    expect(await off(acc, admin)).toEqual({ ok: true, still_admin: true, login_list: "no_list" });
    expect(await count("SELECT COUNT(*) AS n FROM admins WHERE email = ?1", admin)).toBe(1);
  });

  it("the preview names earlier addresses, and nobody deletes the account that had theirs", async () => {
    const [now, old] = [freshEmail("now"), freshEmail("old")];
    const acc = await ensureAccount(old);
    await at(acc, now);
    await off(acc, old);
    await run("INSERT INTO admins (email, added_by, added_at) VALUES (?1, 'x', 1)", old);
    const preview = await jsonOf(await call(`${A}/accounts/${acc}/deletion-preview`, { as: old }));
    expect(preview).toMatchObject({ addresses: [now], former_addresses: [old], refused: "own_account" });
    expect((await del(acc, now, old)).status).toBe(409);
    // an earlier address does not confirm
    expect((await del(acc, old)).status).toBe(409);
    expect((await del(acc, now)).status).toBe(202);
  });

  it("an earlier address that is a bootstrap administrator's, or waits for its own invitation, is left alone", async () => {
    const [now, invited] = [freshEmail("now"), freshEmail("inv")];
    const acc = await ensureAccount(now);
    for (const old of [invited, ADMIN]) {
      await run("INSERT INTO audit_log (id, at, actor_email, action, target, detail) VALUES (?1, 1, 'x', 'identity.detach', ?2, ?3)", ulid(), acc, JSON.stringify({ email: old }));
    }
    await run(
      "INSERT INTO invites (email, created_at, created_by, expires_at, mail_state, list_state) VALUES (?1, 1, ?2, ?3, 'none', 'off')",
      invited, ADMIN, Date.now() + 1e9,
    );
    expect((await jsonOf(await call(`${A}/accounts/${acc}/deletion-preview`, { as: ADMIN }))).former_addresses).toEqual([]);
    expect((await del(acc, now)).status).toBe(202);
    expect(await q("SELECT email FROM invites WHERE email = ?1", invited).first()).toEqual({ email: invited });
  });
});
