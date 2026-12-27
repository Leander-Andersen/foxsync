// What the administrator's pages ask beyond the older answers: the state of the last test mail, who has not got an
// invitation mail, the computers a channel change reaches, and diagnostics by computer or person.
import { describe, expect, it } from "vitest";
import { diagDB } from "../../src/diag/store";
import { ADMIN, baseEnv, call, enrollDevice, freshEmail, jsonOf } from "./helpers";
import { env, freshKit, invite, list, mailSetUp, q, run } from "./invitekit";

freshKit();

describe("invitations: who has not got the mail", () => {
  it("counts them and lists them as one state", async () => {
    await mailSetUp();
    expect((await list()).mail_test).toBe("never");
    await q("UPDATE mail_settings SET last_test_at = 1, last_test_error = 'login:535'").run();
    expect((await list()).mail_test).toBe("failed");
    await q("UPDATE mail_settings SET last_test_error = NULL").run();
    expect((await list()).mail_test).toBe("ok");
    const names = ["a", "b", "c", "d"].map((x) => `ux-${x}@example.org`);
    await invite(names.map((email) => ({ email })));
    await q("UPDATE invites SET mail_state = 'sent' WHERE email = ?1", names[0]).run();
    await q("UPDATE invites SET mail_state = 'failed' WHERE email = ?1", names[1]).run();
    await q("UPDATE invites SET mail_state = 'none' WHERE email = ?1", names[2]).run();
    const all = await list("?limit=200");
    expect(all.mail_counts).toEqual({ sent: 1, failed: 1, unsent: 2 });
    const without = await list("?limit=200&state=unmailed");
    expect(without.invites.map((i: { email: string }) => i.email).sort()).toEqual(names.slice(1));
    expect(without.total).toBe(3);
    expect((await call("/app/api/admin/invites?state=nonsense", { as: ADMIN }, env())).status).toBe(400);
  });
});

describe("updates: the computers a change of the server channel reaches", () => {
  it("leaves out accounts with a channel of their own", async () => {
    const overview = async () => jsonOf(await call("/app/api/admin/update-target", { as: ADMIN }));
    const before = (await overview()).devices_following;
    const email = freshEmail("uxchan");
    await enrollDevice("follows", email);
    const own = freshEmail("uxown");
    await enrollDevice("own", own);
    await q("UPDATE accounts SET update_channel = 'beta' WHERE id = (SELECT account_id FROM identities WHERE email = ?1)", own).run();
    expect((await overview()).devices_following).toBe(before + 1);
  });
});

describe("diagnostics by computer or person", () => {
  it("finds by computer name and by the person's address, and nothing for a stranger", async () => {
    const db = (await diagDB(baseEnv()))!;
    await db.prepare("DELETE FROM diag_events").run();
    const email = freshEmail("uxdiag");
    const a = await enrollDevice("kitchen-pc", email);
    const b = await enrollDevice("shed-pc", freshEmail("uxother"));
    for (const d of [a, b]) {
      expect((await call("/api/diag/choice", { method: "PUT", token: d.access, json: { on: true } })).status).toBe(200);
      const answered = (await jsonOf(await call("/api/diag", { token: d.access }))).answered;
      const event = { time: Math.floor(Date.now() / 1000), version: "0.13.0", os: "linux", os_version: "7", arch: "amd64", browser: "firefox", step: "push", code: "offline", count: 1 };
      expect((await call("/api/diag/events", { method: "POST", token: d.access, json: { answered, events: [event] } })).status).toBe(200);
    }
    const seen = async (query: string) => (await jsonOf(await call("/app/api/admin/diag" + query, { as: ADMIN }))).events.map((e: { computer: string }) => e.computer).sort();
    expect(await seen("")).toEqual(["kitchen-pc", "shed-pc"]);
    expect(await seen("?q=kitchen")).toEqual(["kitchen-pc"]);
    expect(await seen("?q=" + encodeURIComponent(email.toUpperCase()))).toEqual(["kitchen-pc"]);
    expect(await seen("?q=nobody-has-this")).toEqual([]);
    expect(await seen("?q=" + encodeURIComponent("%' OR 1=1 --"))).toEqual([]);
  });
});
