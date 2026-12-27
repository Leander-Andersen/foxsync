// The invitation mail (DESIGN sections 98 and 100): the limits count what was sent, however it was asked for, and
// failed mails can be sent again together.
import { describe, expect, it } from "vitest";
import { runInviteJobs } from "../../src/invites";
import { ADMIN, call, freshEmail, jsonOf } from "./helpers";
import { A, env, fakeMail, freshKit, invite, list, mailSetUp, q, resend, run, sent, smtp, withdraw } from "./invitekit";

freshKit();

describe("the limits", () => {
  it("withdrawing and inviting again does not get round them or the hour's pause", async () => {
    await mailSetUp(1, 1);
    const a = freshEmail("m1");
    for (let i = 0; i < 4; i++) {
      await invite([{ email: a }]);
      await run();
      await withdraw(a);
    }
    expect(sent().length).toBe(1);
  });
  it("the hour's pause holds with room in the limits too", async () => {
    await mailSetUp();
    const a = freshEmail("pause");
    await invite([{ email: a }]); await run(); await withdraw(a);
    const r = (await invite([{ email: a }]))[0] as { result: string; mail_after?: number };
    expect(r.result).toBe("added");
    expect(r.mail_after).toBeGreaterThan(Date.now() + 3_500_000);
    await run();
    expect(sent().length).toBe(1);
  });
  it("a mail that is sent again counts beside the first one", async () => {
    await mailSetUp(100, 2);
    await invite([{ email: freshEmail("m2") }]);
    await run();
    fakeMail({ answer: (v) => (v === "RCPT" ? "550 no" : null) });
    const b = freshEmail("m2b");
    await invite([{ email: b }]);
    for (let i = 0; i < 5; i++) {
      await run();
      await resend(b);
    }
    expect(smtp.commands.filter((c) => c.startsWith("RCPT")).length).toBe(1);
  });
  it("the test mail counts", async () => {
    await mailSetUp(100, 1);
    expect((await call(`${A}/mail/test`, { method: "POST", as: ADMIN, json: {} }, env())).status).toBe(200);
    await invite([{ email: freshEmail("t") }]);
    await run();
    expect(sent().length).toBe(1);
  });
});

describe("after an outage", () => {
  const people = (n: number) => Array.from({ length: n }, () => ({ email: freshEmail("m3") }));

  it("of days, everything that waited goes without anybody doing anything", async () => {
    await mailSetUp();
    fakeMail({ openError: "refused" });
    await invite(people(30));
    for (let t = 0; t < 20; t++) {
      await run();
      await q("UPDATE mail_settings SET hold_until = 1").run();
    }
    expect((await list()).failed).toBe(0);
    fakeMail();
    for (let i = 0; i < 4; i++) await runInviteJobs(env(), Date.now() + 30_000);
    expect(sent().length).toBe(30);
  });

  it("the page says that the queue is held and why", async () => {
    await mailSetUp();
    fakeMail({ openError: "refused" });
    await invite(people(1));
    await run();
    const l = await list();
    expect(l.mail_held.error).toBe("refused");
    expect(l.mail_held.until).toBeGreaterThan(Date.now());
    // "try again" asks the server at once
    fakeMail();
    await call(`${A}/invites/retry`, { method: "POST", as: ADMIN, json: {} }, env());
    expect((await run()).sent).toBe(1);
    expect((await list()).mail_held).toBeNull();
  });

  it("failed ones are sent again together, except refused addresses", async () => {
    await mailSetUp();
    const all = people(30);
    await invite(all);
    await q("UPDATE invites SET mail_state = 'failed', mail_error = 'recipient_refused:451'").run();
    await q("UPDATE invites SET mail_error = 'recipient_refused:550' WHERE email = ?1", all[0]!.email).run();
    expect(await list()).toMatchObject({ failed: 30, failed_again: 29 });
    const r = await jsonOf(await call(`${A}/invites/resend-failed`, { method: "POST", as: ADMIN, json: {} }, env()));
    expect(r.queued).toBe(29);
    for (let i = 0; i < 4; i++) await run();
    expect(sent().length).toBe(29);
    expect((await list()).failed).toBe(1);
  });
});
