// Who an invitation is for (DESIGN section 100): never two people in one account, nobody refused before without a
// word, and an address that got an account another way.
import { describe, expect, it } from "vitest";
import { ADMIN, call, ensureAccount, freshEmail, jsonOf } from "./helpers";
import { A, accountsOf, all, cf, env, freshKit, invite, list, mailSetUp, q, resend, run, sent, session, stateOf, withList } from "./invitekit";

freshKit();

type P = { email: string; alias?: string; name?: string; invite_refused?: boolean };
const outcomes = async (people: P[], dry_run = false) => {
  const r = await call(`${A}/invites`, { method: "POST", as: ADMIN, json: { people, send_mail: true, dry_run } }, env());
  expect(r.status).toBe(200);
  return (await jsonOf(r)).results as { email: string; result: string; with?: string; account?: string; mail_after?: number; denied?: string }[];
};
const invited = async () => (await all("SELECT email FROM invites")).map((r) => r.email);

describe("two people never end up in one account", () => {
  it("one person's login name that is another's mail address: neither is invited", async () => {
    const a = freshEmail("p4a"), b = freshEmail("p4b"), c = freshEmail("p4c");
    const r = await outcomes([{ email: a, alias: b, name: "Anna" }, { email: b, alias: c, name: "Kari" }]);
    expect(r.map((x) => [x.result, x.with])).toEqual([["conflict", b], ["conflict", a]]);
    expect(await invited()).toEqual([]);
  });
  it("a shared address with two names: neither", async () => {
    const info = freshEmail("info");
    expect((await outcomes([{ email: info, name: "Ola" }, { email: info, name: "Kari" }])).map((x) => x.result)).toEqual(["conflict", "conflict"]);
  });
  it("the same person named twice is invited once", async () => {
    const a = freshEmail("twice"), b = freshEmail("twiceb");
    expect((await outcomes([{ email: a, name: "Ola" }, { email: a, alias: b, name: "ola" }])).map((x) => x.result)).toEqual(["exists", "added"]);
    expect(await outcomes([{ email: a, alias: b, name: "Ola" }])).toMatchObject([{ result: "exists", with: a }]);
    expect(await outcomes([{ email: b }])).toMatchObject([{ result: "exists", with: a }]);
  });
  it("an address in an open invitation of somebody else is not invited", async () => {
    const a = freshEmail("open"), b = freshEmail("openb"), c = freshEmail("openc");
    await invite([{ email: a, alias: b, name: "Anna" }]);
    expect(await outcomes([{ email: b, name: "Kari" }])).toMatchObject([{ result: "conflict", with: a }]);
    expect(await outcomes([{ email: b, alias: c }])).toMatchObject([{ result: "conflict", with: a }]);
    expect(await invited()).toEqual([a]);
  });
  it("an address of an account of somebody else is named with the account", async () => {
    const a = freshEmail("acc"), b = freshEmail("accb");
    await ensureAccount(a);
    const r = await outcomes([{ email: a, alias: b, name: "Somebody Else" }]);
    expect(r).toMatchObject([{ result: "conflict", with: a }]);
    expect(r[0]!.account).toBeTruthy();
    expect(await outcomes([{ email: a }])).toMatchObject([{ result: "has_account" }]);
  });
  it("a dry run says the same and changes nothing", async () => {
    const a = freshEmail("dry"), b = freshEmail("dryb");
    await call("/app/api/signup", { method: "POST", as: b, json: {} }, env());
    expect((await outcomes([{ email: a }, { email: b }], true)).map((x) => x.result)).toEqual(["added", "approved"]);
    expect(await invited()).toEqual([]);
    expect(await accountsOf(b)).toEqual([]);
  });
});

describe("refused before", () => {
  const refused = async () => {
    const a = freshEmail("no");
    await call("/app/api/signup", { method: "POST", as: a, json: {} }, env());
    await call(`${A}/signups/${encodeURIComponent(a)}/deny`, { method: "POST", as: ADMIN, json: {} }, env());
    return a;
  };
  it("is said, and not invited without a confirmation", async () => {
    const a = await refused(), b = freshEmail("first");
    for (const p of [{ email: a }, { email: b, alias: a }]) {
      expect(await outcomes([p])).toMatchObject([{ result: "denied", denied: a }]);
    }
    expect(await invited()).toEqual([]);
    expect((await session(a)).account).toBeNull();
    expect(await outcomes([{ email: a, invite_refused: true }])).toMatchObject([{ result: "added" }]);
  });
});

describe("an address that got an account another way", () => {
  it.each(["second", "first"])("uses up only that one of two (%s)", async (which) => {
    const e = withList(), a = freshEmail("l6"), b = freshEmail("l6b"), c = freshEmail("l6c");
    await ensureAccount(c);
    await invite([{ email: a, alias: b }], e); await run(e);
    const [other, kept] = which === "second" ? [b, a] : [a, b];
    const id = (await accountsOf(c))[0].account_id;
    expect((await call(`${A}/accounts/${id}/identities`, { method: "POST", as: ADMIN, json: { email: other } }, e)).status).toBe(201);
    await run(e); await run(e);
    expect(await stateOf(kept)).toBe("no_mail");
    expect((await list()).invites.find((i: any) => i.email === kept).alias).toBeNull();
    expect((await session(kept, e)).account).not.toBeNull();
    expect((await accountsOf(kept))[0].account_id).not.toBe(id);
    expect(cf.items.sort()).toEqual([a, b].sort());
  });
});

it("a waiting request with a name of 40 emoji is approved, not called an account", async () => {
  const a = freshEmail("p1");
  await call("/app/api/signup", { method: "POST", as: a, json: {} }, env());
  const r = await invite([{ email: a, name: "\u{1F98A}".repeat(40) }]);
  expect({ r: r[0]!.result, account: (await accountsOf(a)).length }).toEqual({ r: "approved", account: 1 });
});

it("both addresses had asked: no request is left waiting for somebody who has an account", async () => {
  const a = freshEmail("p2"), b = freshEmail("p2b");
  for (const x of [a, b]) await call("/app/api/signup", { method: "POST", as: x, json: {} }, env());
  await invite([{ email: a, alias: b }]);
  expect(await all("SELECT email FROM signup_requests WHERE status = 'pending' AND email IN (?1, ?2)", a, b)).toEqual([]);
});

it("an address that is not surely one is not invited", async () => {
  const r = await outcomes([{ email: "ola@firm" }, { email: "a..b@example.org" }, { email: "x@example.123" }, { email: "ok@example.org", alias: "kari@firm" }]);
  expect(r.map((x) => x.result)).toEqual(["invalid", "invalid", "invalid", "invalid"]);
});

it("the mail prints no second address, which could look like a link to another site", async () => {
  await mailSetUp();
  const a = freshEmail("m4");
  expect((await invite([{ email: a, alias: "www.evil.example/login?x=1@example.org" }]))[0]!.result).toBe("added");
  await run();
  expect(sent()[0]!.text).toContain(a);
  expect(sent()[0]!.text).not.toMatch(/evil/);
});
