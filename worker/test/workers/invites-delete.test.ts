// Invitations next to deleting an account (DESIGN sections 95 and 100), and that every write of an administrator looks
// again who is asking.
import { describe, expect, it } from "vitest";
import { asAdmin } from "../../src/admins";
import * as I from "../../src/invites";
import * as M from "../../src/mail";
import { ulid } from "../../src/util";
import { ADMIN, call, enrollDevice, ensureAccount, freshEmail, jsonOf } from "./helpers";
import { A, accountsOf, again, all, cf, env, freshKit, invite, list, one, q, run, session, withList } from "./invitekit";

freshKit();

const remove = async (email: string) => {
  const acc = (await one("SELECT account_id FROM identities WHERE email = ?1", email)).account_id;
  expect((await call(`${A}/accounts/${acc}/delete`, { method: "POST", as: ADMIN, json: { confirm: email } })).status).toBe(202);
};

it("deleting one of the two of an invitation keeps the other person, on the login list too", async () => {
  const e = withList(), gone = freshEmail("del"), stays = freshEmail("keeps");
  await invite([{ email: gone, alias: stays }], e);
  await run(e);
  expect(cf.items.sort()).toEqual([gone, stays].sort());
  // two accounts of their own (a sign-in would use the invitation and put both addresses in one)
  for (const [n, email] of [gone, stays].entries()) {
    const id = ulid(Date.now() + n);
    await q("INSERT INTO accounts (id, name, created_at) VALUES (?1, 'x', 1)", id).run();
    await q("INSERT INTO identities (email, sub, account_id, created_at) VALUES (?1, NULL, ?2, 1)", email, id).run();
  }
  await q("UPDATE invites SET list_refused = ?2, used_at = NULL WHERE email = ?1", gone, gone).run();
  await remove(gone);
  expect(await all("SELECT email, alias, list_refused FROM invites")).toEqual([{ email: stays, alias: null, list_refused: null }]);
  await again(); await run(e); await run(e);
  expect(cf.items).toEqual([stays]);
  expect(await all("SELECT email FROM access_list_ours")).toEqual([{ email: stays }]);
  expect(await accountsOf(stays)).toHaveLength(1);
});

it("an address foxsync added leaves with its account although no invitation remembers it", async () => {
  const e = withList(), a = freshEmail("ours");
  await invite([{ email: a }], e);
  await run(e);
  await ensureAccount(a);
  await q("DELETE FROM invites").run();
  await remove(a);
  expect(await all("SELECT email FROM access_list_removals")).toEqual([{ email: a }]);
});

it("an address still waiting to leave the login list can be invited again", async () => {
  const e = withList(), a = freshEmail("back");
  await invite([{ email: a }], e);
  await run(e);
  await ensureAccount(a);
  await remove(a);
  expect(await all("SELECT email FROM access_list_removals")).toEqual([{ email: a }]);
  expect((await invite([{ email: a }], e))[0]!.result).toBe("added");
  expect(await all("SELECT email FROM access_list_removals")).toEqual([]);
  await again(); await run(e); await run(e);
  expect(cf.items).toEqual([a]);
  await session(a, e);
  expect(await accountsOf(a)).toHaveLength(1);
});

it("a computer of an administrator approves a waiting request by inviting, under its own label", async () => {
  const admin = freshEmail("pc");
  const token = (await enrollDevice("a", admin)).access;
  await q("INSERT INTO admins (email, added_by, added_at) VALUES (?1, 'x', 1)", admin).run();
  const asking = freshEmail("asks");
  await call("/app/api/signup", { method: "POST", as: asking }, env());
  const r = await call("/api/admin/invites", { method: "POST", token, json: { people: [{ email: asking }], send_mail: false } }, env());
  expect(r.status).toBe(200);
  expect((await jsonOf(r)).results[0].result).toBe("approved");
  expect(await one("SELECT decided_by FROM signup_requests WHERE email = ?1", asking)).toEqual({ decided_by: "device:" + admin });
  await q("DELETE FROM admins WHERE email = ?1", admin).run();
});

describe("rights taken away since the request came in", () => {
  const nobody = { label: "gone@example.org", email: "gone@example.org" };
  const user = { email: "gone@example.org", account: null, isAdmin: true, signup: "none" as const };
  const url = new URL("https://sync.example.org/app/api/admin/invites");
  const body = (json: unknown) => new Request(url, { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(json) });

  it("write nothing", async () => {
    const e = env(), waits = freshEmail("waits");
    await invite([{ email: waits }], e, false);
    const before = await all("SELECT * FROM invites");
    const tries: (() => Promise<unknown>)[] = [
      () => I.createInvites(body({ people: [{ email: freshEmail("no") }], send_mail: false }), e, nobody, url),
      () => I.withdrawInvite(e, nobody, waits),
      () => I.retryHeld(e, nobody),
      () => M.deleteMail(e, user),
      () => M.putMail(body({ host: "smtp.example.org", port: 465, username: "a@example.org", password: "made up", from_address: "a@example.org" }), e, url, user),
    ];
    for (const t of tries) await expect(t()).rejects.toMatchObject({ code: "forbidden" });
    expect(await all("SELECT * FROM invites")).toEqual(before);
    expect(await all("SELECT * FROM mail_settings")).toEqual([]);
    await expect(asAdmin(e, nobody, [])).rejects.toMatchObject({ code: "forbidden" });
    expect((await list("", e)).invites).toHaveLength(1);
  });
});
