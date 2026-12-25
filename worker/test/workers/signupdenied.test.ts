import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { ADMIN, call, freshEmail, jsonOf } from "./helpers";


const as = (email: string, path: string, method = "GET") => call(path, { method, as: email, json: method === "GET" ? undefined : {} });

describe("a sign-up that was denied by mistake", () => {
  it("can be approved after all, at once, with an audit line", async () => {
    const email = freshEmail("denied");
    expect((await as(email, "/app/api/signup", "POST")).status).toBe(201);
    expect((await as(ADMIN, `/app/api/admin/signups/${email}/deny`, "POST")).status).toBe(200);
    expect((await as(email, "/app/api/signup", "POST")).status).toBe(429); // the person still waits
    expect((await as(ADMIN, `/app/api/admin/signups/${email}/approve`, "POST")).status).toBe(201);
    const session = await jsonOf(await as(email, "/app/api/session"));
    expect(session.account?.id).toBeTruthy();
    const line = await env.DB.prepare("SELECT detail FROM audit_log WHERE action = 'signup.approve' AND target = ?1").bind(email).first<{ detail: string }>();
    expect(JSON.parse(line!.detail).was_denied).toBe(true);
    // approving twice stays refused
    expect((await as(ADMIN, `/app/api/admin/signups/${email}/approve`, "POST")).status).toBe(404);
  });
});
