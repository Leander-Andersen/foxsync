// Problem reports (design section 122): sent by a computer, read by administrators, gone after 90 days.
import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { pruneReports } from "../../src/reportsPrune";
import { ADMIN, baseEnv, call, enrollDevice, freshEmail, jsonOf } from "./helpers";

const A = "/app/api/admin";
const report = (words: string) => ({ format: 1, what_went_wrong: words, computer: { foxsync: "1.2.3" }, log: [] });
const send = (token: string, json: unknown) => call("/api/reports", { method: "POST", token, json });
const sent = async (token: string, words: string) => (await jsonOf<{ number: string }>(await send(token, report(words)))).number;

describe("problem reports", () => {
  it("is taken from a computer, listed for its person and the administrators, marked done and deleted", async () => {
    const email = freshEmail("rep");
    const d = await enrollDevice("Work", email);
    const res = await send(d.access, report("the bookmarks are gone <script>x</script>"));
    expect(res.status).toBe(201);
    const { number } = await jsonOf<{ number: string }>(res);
    expect(number).toMatch(/^[A-HJ-NP-Z2-9]{4}$/);
    const mine = await jsonOf<any>(await call("/app/api/reports", { as: email }));
    expect(mine.reports).toMatchObject([{ number, done: false, device: "Work", version: "1.2.3" }]);
    const one = await jsonOf<any>(await call(`${A}/reports/${number}`, { as: ADMIN }));
    expect(JSON.parse(one.body).what_went_wrong).toContain("<script>");
    expect((await call(`${A}/reports/${number}/done`, { method: "POST", as: ADMIN, json: { done: true } })).status).toBe(200);
    expect((await jsonOf<any>(await call("/app/api/reports", { as: email }))).reports[0].done).toBe(true);
    const data = await jsonOf<any>(await call("/api/export", { token: d.access }));
    expect(data.problem_reports[0].number).toBe(number);
    expect((await call(`${A}/reports/${number}`, { method: "DELETE", as: ADMIN })).status).toBe(200);
    expect((await call(`${A}/reports/${number}`, { as: ADMIN })).status).toBe(404);
    const actions = (await env.DB.prepare("SELECT action FROM audit_log WHERE target = ?1 ORDER BY id").bind(number).all<{ action: string }>()).results.map((r) => r.action);
    expect(actions).toEqual(["report.done", "report.delete"]);
  });

  it("is not for others: another account sees none, and nobody but an administrator reads one", async () => {
    const d = await enrollDevice("Shop", freshEmail("own"));
    const number = await sent(d.access, "mine");
    const other = freshEmail("other");
    await enrollDevice("Other", other);
    expect((await jsonOf<any>(await call("/app/api/reports", { as: other }))).reports).toEqual([]);
    expect((await call(`${A}/reports/${number}`, { as: other })).status).toBe(403);
    expect((await call("/api/admin/reports", { token: d.access })).status).toBe(403);
    expect((await call("/api/reports", { method: "POST", json: report("no login") })).status).toBe(401);
  });

  it("takes 10 a day from one computer, no more than 210 KiB, and only a report", async () => {
    const d = await enrollDevice("Loud", freshEmail("loud"));
    for (let i = 0; i < 10; i++) expect((await send(d.access, report("n" + i))).status).toBe(201);
    const over = await send(d.access, report("one more"));
    expect(over.status).toBe(429);
    expect((await jsonOf<any>(over)).error).toBe("too_many_reports");
    const e = await enrollDevice("Big", freshEmail("big"));
    expect((await send(e.access, report("x".repeat(220 * 1024)))).status).toBe(413);
    for (const bad of [{ format: 2, what_went_wrong: "" }, { format: 1 }, [1], "text"]) expect((await send(e.access, bad)).status).toBe(400);
  });

  it("ends after 90 days", async () => {
    const d = await enrollDevice("Old", freshEmail("old"));
    const number = await sent(d.access, "old");
    const there = () => env.DB.prepare("SELECT 1 AS x FROM problem_reports WHERE number = ?1").bind(number).first();
    await pruneReports(baseEnv(), Date.now() + 89 * 24 * 3600 * 1000);
    expect(await there()).not.toBeNull();
    await pruneReports(baseEnv(), Date.now() + 91 * 24 * 3600 * 1000);
    expect(await there()).toBeNull();
  });
});
