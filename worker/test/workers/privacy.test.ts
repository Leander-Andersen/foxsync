import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { cleanupAuth } from "../../src/gc";
import { PRIVACY_VERSION } from "../../src/privacyData";
import { ADMIN, call, enrollDevice, freshEmail, jsonOf, newProfile, withVars } from "./helpers";

// Design section 113: the public page, who is responsible, "I have read it", a person's own data, and the sign-up clean-up.

const setWho = (b: Record<string, string>, as = ADMIN) => call("/app/api/admin/privacy", { method: "PUT", as, json: b });

describe("the privacy page", () => {
  it("is served to anybody, without a sign-in, and says when nobody is named", async () => {
    const r = await call("/privacy", {}, withVars({ DEV_BYPASS_ACCESS: "false", ACCESS_AUD: "x" }));
    expect(r.status).toBe(200);
    expect(r.headers.get("content-type")).toContain("text/html");
    expect(r.headers.get("content-security-policy")).toContain("style-src");
    const html = await r.text();
    expect(html).toContain("Not filled in yet");
    expect(html).toContain("Request logs are on");
    expect(html).not.toContain("<script");
  });

  it("shows who the administrator named, escaped; only an administrator may set it", async () => {
    const who = freshEmail("p");
    await enrollDevice("PC", who);
    expect((await setWho({ name: "x", contact: "y" }, who)).status).toBe(403);
    expect((await jsonOf(await call("/app/api/admin/privacy", { as: ADMIN }))).set).toBe(false);
    const r = await setWho({ name: "Alice <b>", contact: "privacy@example.org", address: "Street 1\nTown", country: "Norway" });
    expect(await jsonOf(r)).toMatchObject({ set: true, name: "Alice <b>" });
    const html = await (await call("/privacy")).text();
    expect(html).toContain("Alice &#60;b&#62;");
    expect(html).toContain("Street 1<br>Town");
    expect((await setWho({ name: "x".repeat(200), contact: "y" })).status).toBe(400);
    await setWho({});
    expect((await jsonOf(await call("/app/api/admin/privacy", { as: ADMIN }))).set).toBe(false);
  });
});

describe("I have read it", () => {
  it("is stored once per account with version and time, by website or computer, and nothing waits for it", async () => {
    const who = freshEmail("p");
    const dev = await enrollDevice("PC", who);
    // a computer works without it
    await newProfile(dev, "Work");
    const before = await jsonOf(await call("/api/privacy", { token: dev.access }));
    expect(before).toMatchObject({ version: PRIVACY_VERSION, seen: null });
    expect(before.url).toMatch(/\/privacy$/);
    expect((await call("/app/api/privacy/seen", { method: "POST", as: who, json: { version: PRIVACY_VERSION + 1 } })).status).toBe(409);
    const after = await jsonOf(await call("/app/api/privacy/seen", { method: "POST", as: who, json: { version: PRIVACY_VERSION } }));
    expect(after.seen).toBe(PRIVACY_VERSION);
    expect(after.seen_at).toBeGreaterThan(0);
    const again = await jsonOf(await call("/api/privacy/seen", { method: "POST", token: dev.access, json: { version: PRIVACY_VERSION } }));
    expect(again.seen_at).toBe(after.seen_at);
  });
});

describe("my data as a file", () => {
  it("has what is held about this account and nothing about anybody else", async () => {
    const [me, other] = [freshEmail("mine"), freshEmail("theirs")];
    const dev = await enrollDevice("My PC", me);
    const theirs = await enrollDevice("Their PC", other);
    const pid = await newProfile(dev, "Work");
    await newProfile(theirs, "Shop");
    const r = await call("/app/api/export", { as: me });
    expect(r.status).toBe(200);
    expect(r.headers.get("content-disposition")).toContain("attachment");
    const text = await r.text();
    const data = JSON.parse(text);
    expect(data.sign_ins[0].email).toBe(me);
    expect(data.computers[0].name).toBe("My PC");
    expect(data.profiles[0].id).toBe(pid);
    expect(data.not_in_here.join(" ")).toContain("encrypted");
    for (const s of [other, "Their PC", "Shop", ADMIN, "token_hash", "ip_hash"]) expect(text).not.toContain(s);
    // a computer gets the same for its own account only
    const d = await jsonOf(await call("/api/export", { token: theirs.access }));
    expect(d.computers.map((c: { name: string }) => c.name)).toEqual(["Their PC"]);
  });
});

describe("sign-up requests of people who got no account", () => {
  it("are deleted after 90 days", async () => {
    const now = Date.now();
    const DAY = 86_400_000;
    const put = (email: string, status: string, created: number, decided: number | null) =>
      env.DB.prepare("INSERT INTO signup_requests (email, status, created_at, decided_at) VALUES (?1, ?2, ?3, ?4)").bind(email, status, created, decided).run();
    await put("old-denied@example.org", "denied", now - 200 * DAY, now - 91 * DAY);
    await put("old-pending@example.org", "pending", now - 91 * DAY, null);
    await put("new-denied@example.org", "denied", now - 200 * DAY, now - 89 * DAY);
    await put("old-approved@example.org", "approved", now - 200 * DAY, now - 200 * DAY);
    await cleanupAuth(env, now);
    const { results } = await env.DB.prepare("SELECT email FROM signup_requests WHERE email LIKE '%-%@example.org' AND (email LIKE 'old%' OR email LIKE 'new%') ORDER BY email").all<{ email: string }>();
    expect(results.map((r) => r.email)).toEqual(["new-denied@example.org", "old-approved@example.org"]);
  });
});
