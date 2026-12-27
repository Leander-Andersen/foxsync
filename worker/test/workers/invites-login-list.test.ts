// The Cloudflare login list when things go wrong (DESIGN section 100): odd answers, cut-off calls, refused addresses,
// a full list, and addresses that stop being needed.
import { describe, expect, it } from "vitest";
import { LIST_MAX } from "../../src/accessList";
import { ADMIN, call, ensureAccount, freshEmail, jsonOf } from "./helpers";
import { A, accountsOf, again, all, cf, env, freshKit, invite, list, mailSetUp, q, run, sent, session, stateOf, withList, withdraw } from "./invitekit";

freshKit();

describe("an answer that is not the whole list", () => {
  it("does not make the server forget a removal", async () => {
    const e = withList(), a = freshEmail("l1");
    await invite([{ email: a }], e); await run(e);
    expect(cf.items).toContain(a);
    cf.odd = true;
    await withdraw(a, e); await run(e);
    expect((await list("", e)).list.last_error).toBe("bad_answer");
    cf.odd = false; await again(); await run(e); await run(e);
    expect(cf.items).not.toContain(a);
  });
  it("cut short (fewer entries than it says there are) changes nothing", async () => {
    const e = withList(), a = freshEmail("short");
    await invite([{ email: a }], e); await run(e);
    await withdraw(a, e);
    cf.short = true; await again(); await run(e);
    expect((await list("", e)).list.last_error).toBe("bad_answer");
    expect(await all("SELECT email FROM access_list_removals")).toEqual([{ email: a }]);
    cf.short = false; await again(); await run(e);
    expect(cf.items).not.toContain(a);
  });
});

it("an address added in a call that was cut off is still ours, and goes when withdrawn", async () => {
  const e = withList(), a = freshEmail("l2"), b = freshEmail("l2b");
  await invite([{ email: a, alias: b }], e);
  cf.cut = true; await run(e); cf.cut = false;
  expect(cf.items).toContain(a);
  await again(); await run(e);
  await withdraw(a, e); await run(e);
  expect(cf.items).toEqual([]);
});

describe("an address Cloudflare refuses", () => {
  it("does not block the others and their mail, and is named", async () => {
    const e = withList(); await mailSetUp();
    cf.bad = (v) => v.startsWith("refused");
    const bad = "refused-" + freshEmail("x");
    await invite([{ email: bad }], e);
    const others = Array.from({ length: 5 }, () => freshEmail("l3"));
    await invite(others.map((email) => ({ email })), e);
    for (let i = 0; i < 5; i++) { await again(); await run(e); }
    expect({ items: cf.items.length, mails: sent().length }).toEqual({ items: 5, mails: 5 });
    const row = (await list(`?q=${encodeURIComponent(bad)}`, e)).invites[0];
    expect([row.state, row.mail_error, row.list_refused, row.list_pending]).toEqual(["failed", "list_refused", bad, false]);
    // trying again after it was put right
    cf.bad = null;
    await call(`${A}/invites/retry`, { method: "POST", as: ADMIN, json: {} }, e);
    await run(e); await run(e);
    expect(cf.items).toContain(bad);
    expect(sent().map((m) => m.to)).toContain(bad);
  });
  it("in the second place leaves the invitation usable", async () => {
    const e = withList(), a = freshEmail("sec"), b = "refused-" + freshEmail("x");
    cf.bad = (v) => v.startsWith("refused");
    await invite([{ email: a, alias: b }], e); await run(e);
    expect(cf.items).toEqual([a]);
    const row = (await list(`?q=${encodeURIComponent(a)}`, e)).invites[0];
    expect([row.state, row.list_refused, row.list_pending]).toEqual(["no_mail", b, false]);
  });
  it("as a removal does not block additions, and is named", async () => {
    const e = withList(), a = freshEmail("l4"), b = freshEmail("l4b");
    await invite([{ email: a }], e); await run(e); await withdraw(a, e);
    cf.badRemove = (v) => v === a;
    await invite([{ email: b }], e);
    for (let i = 0; i < 4; i++) { await again(); await run(e); }
    expect(cf.items).toContain(b);
    const l = (await list("", e)).list;
    expect([l.refused_removals, l.removals]).toEqual([[a], 0]);
  });
});

it("a full list does not hold the mail of somebody who is on it already", async () => {
  const e = withList(); await mailSetUp();
  const c = freshEmail("l7");
  cf.items = [c, ...Array.from({ length: LIST_MAX - 1 }, (_, i) => `x${i}@example.net`)];
  await invite(Array.from({ length: 30 }, () => ({ email: freshEmail("l7n") })), e);
  await q("UPDATE invites SET created_at = created_at - 1000").run();
  await invite([{ email: c }], e);
  for (let i = 0; i < 3; i++) { await again(); await run(e); }
  expect(sent().map((m) => m.to)).toContain(c);
});

describe("an address taken off an account", () => {
  const detach = async (e: ReturnType<typeof withList>, of: string, address: string) => {
    const id = (await accountsOf(of))[0].account_id;
    const r = await call(`${A}/accounts/${id}/identities/${encodeURIComponent(address)}`, { method: "DELETE", as: ADMIN, json: {} }, e);
    expect(r.status).toBe(200);
    return (await jsonOf(r)).login_list;
  };
  it("goes off the list when foxsync added it", async () => {
    const e = withList(), a = freshEmail("l5"), b = freshEmail("l5b");
    await invite([{ email: a, alias: b }], e); await run(e); await session(a, e);
    expect(await detach(e, a, b)).toBe("leaving");
    await run(e); await run(e);
    expect(cf.items).toEqual([a]);
  });
  it("stays when somebody added it by hand, and the answer says so", async () => {
    const e = withList(), a = freshEmail("hand"), b = freshEmail("handb");
    cf.items = [b];
    await invite([{ email: a, alias: b }], e); await run(e); await session(a, e);
    expect(await detach(e, a, b)).toBe("by_hand");
    await run(e);
    expect(cf.items.sort()).toEqual([a, b].sort());
  });
  it("stays while an open invitation needs it, and goes after that", async () => {
    const e = withList(), a = freshEmail("open"), b = freshEmail("openb");
    await ensureAccount(a);
    await invite([{ email: b }], e); await run(e);
    const id = (await accountsOf(a))[0].account_id;
    // attached by hand while invited, then taken off again before the invitation was looked at
    await q("INSERT INTO identities (email, sub, account_id, created_at) VALUES (?1, NULL, ?2, 1)", b, id).run();
    expect(await detach(e, a, b)).toBe("needed");
    await run(e);
    expect(cf.items).toContain(b);
    await withdraw(b, e); await run(e);
    expect(cf.items).not.toContain(b);
    expect(await stateOf(b)).toBe("withdrawn");
  });
});
