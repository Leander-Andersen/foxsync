// What the tests of invitations share: a made-up Cloudflare and a made-up mail server. Nothing leaves this process.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { LIST_MAX, setListFetchForTests } from "../../src/accessList";
import { VALID_MS } from "../../src/invites";
import { setMailTransportForTests } from "../../src/mail";
import worker from "../../src/index";
import { JOBS_CRON, runJobs } from "../../src/jobs";
import { ulid } from "../../src/util";
import { FakeSmtp, type FakeOptions } from "../lib/fakesmtp";
import { ADMIN, baseEnv, call, ensureAccount, enrollDevice, freshEmail, jsonOf, type TestEnv } from "./helpers";

export const TOKEN = "cf-token-that-must-never-show-up-0123456789";
export const ACCOUNT = "a".repeat(32);
export const LIST = "11111111-2222-3333-4444-555555555555";
export const A = "/app/api/admin";

export const db = () => baseEnv().DB;
export const q = (sql: string, ...b: unknown[]) => db().prepare(sql).bind(...b);
export const all = async <T = any>(sql: string, ...b: unknown[]) => (await q(sql, ...b).all<T>()).results;
export const one = async <T = any>(sql: string, ...b: unknown[]) => (await q(sql, ...b).first<T>())!;

// ---- the made-up Cloudflare ----
export const cf = {
  items: [] as string[],
  calls: [] as { method: string; path: string; body: any }[],
  status: 200,
  odd: false, cut: false, short: false, bad: null as null | ((v: string) => boolean), badRemove: null as null | ((v: string) => boolean),
  /** items per page of the answer */
  perPage: 1000,
  /** runs while a change is under way at Cloudflare */
  during: null as null | (() => Promise<unknown>),
};
export const fakeFetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
  const url = new URL(String(input));
  expect(url.origin).toBe("https://api.cloudflare.com");
  expect(url.pathname.startsWith(`/client/v4/accounts/${ACCOUNT}/gateway/lists/${LIST}`)).toBe(true);
  expect(new Headers(init?.headers).get("authorization")).toBe("Bearer " + TOKEN);
  expect(init?.redirect).toBe("manual");
  const body = init?.body ? JSON.parse(String(init.body)) : null;
  cf.calls.push({ method: init?.method ?? "GET", path: url.pathname, body });
  // a real error answer may quote the request: none of it may reach anybody
  if (cf.status !== 200) return Response.json({ success: false, errors: [{ code: 1000, message: "bad token " + TOKEN }] }, { status: cf.status });
  if (init?.method === "PATCH") {
    if ((body.append ?? []).some((a: any) => cf.bad?.(a.value)) || (body.remove ?? []).some((v: string) => cf.badRemove?.(v))) return Response.json({ success: false, errors: [] }, { status: 400 });
    for (const r of body.remove ?? []) cf.items = cf.items.filter((i) => i !== r);
    for (const a of body.append ?? []) {
      if (cf.items.includes(a.value) || cf.items.length >= LIST_MAX) return Response.json({ success: false, errors: [] }, { status: 400 });
      expect(a.description).toBeUndefined();
      cf.items.push(a.value);
    }
    await cf.during?.();
    if (cf.cut) throw new Error("connection lost");
    return Response.json({ success: true, result: {} });
  }
  if (cf.odd) return Response.json({ success: true, result: null });
  const page = Number(url.searchParams.get("page") ?? "1");
  const pages = Math.max(Math.ceil(cf.items.length / cf.perPage), 1);
  return Response.json({ success: true, result: cf.items.slice((page - 1) * cf.perPage, page * cf.perPage).map((value) => ({ value })), result_info: { total_pages: pages, total_count: cf.items.length + (cf.short ? 1 : 0) } });
}) as typeof fetch;

// ---- the made-up mail server (lib/fakesmtp.ts) ----
export const PASSWORD = "made-up mail password";
export let smtp: FakeSmtp;
export function fakeMail(o: FakeOptions = {}) {
  smtp = new FakeSmtp({ password: PASSWORD, ...o });
  setMailTransportForTests(smtp.transport);
}
/** the mails that arrived, with their text decoded */
export const sent = () =>
  smtp.mails.map((m) => ({ to: m.to, text: new TextDecoder().decode(Uint8Array.from(atob(m.data.slice(m.data.indexOf("\r\n\r\n")).replace(/\s/g, "")), (c) => c.charCodeAt(0))) }));

export const env = (vars: Record<string, string | undefined> = {}): TestEnv => {
  const all: Record<string, string | undefined> = { SETTINGS_KEY: btoa("k".repeat(32)), ...vars };
  return new Proxy(baseEnv(), { get: (t, k) => (k in all ? all[k as string] : Reflect.get(t, k)) });
};
export const withList = () => env({ CF_LIST_TOKEN: TOKEN, CF_ACCOUNT_ID: ACCOUNT, CF_LIST_ID: LIST });

export async function mailSetUp(per_minute = 100, per_hour = 2000) {
  const json = { host: "smtp.example.org", port: 465, username: "alice@example.org", password: PASSWORD, from_name: "foxsync", from_address: "foxsync@example.org", per_minute, per_hour };
  expect((await call(`${A}/mail`, { method: "PUT", as: ADMIN, json }, env())).status).toBe(200);
}

export type Person = { email: string; alias?: string; name?: string };
export async function invite(people: Person[], e: TestEnv = env(), send_mail = true): Promise<{ email: string; result: string }[]> {
  const r = await call(`${A}/invites`, { method: "POST", as: ADMIN, json: { people, send_mail } }, e);
  expect(r.status).toBe(200);
  return (await jsonOf(r)).results;
}
export const run = async (e: TestEnv = env()) => jsonOf(await call(`${A}/invites/run`, { method: "POST", as: ADMIN, json: {} }, e));
export const list = async (query = "?limit=200", e: TestEnv = env()) => jsonOf(await call(`${A}/invites${query}`, { as: ADMIN }, e));
export const session = async (email: string, e: TestEnv = env()) => jsonOf(await call("/app/api/session", { as: email }, e));
export const stateOf = async (email: string) => (await list(`?limit=1&q=${encodeURIComponent(email)}`)).invites[0]?.state;
export const accountsOf = async (email: string) => all("SELECT account_id FROM identities WHERE email = ?1", email);

export function freshKit() {
  beforeEach(async () => {
  cf.items = [];
  cf.calls = [];
  cf.status = 200;
  cf.odd = cf.cut = cf.short = false;
  cf.bad = cf.badRemove = null;
  cf.perPage = 1000;
  cf.during = null;
  setListFetchForTests(fakeFetch);
  fakeMail();
  await db().batch([
    q("DELETE FROM invites"),
    q("DELETE FROM access_list_removals"),
    q("DELETE FROM mail_settings"),
    q("DELETE FROM access_list_ours"),
    q("DELETE FROM mail_sends"),
    q("UPDATE invite_state SET origin = NULL, list_lease = NULL, list_error = NULL, list_next_at = NULL, list_used = NULL, list_missing = NULL, list_checked_at = NULL"),
  ]);
});
afterEach(() => {
  setListFetchForTests(null);
  setMailTransportForTests(null);
  vi.useRealTimers();
});
}
export const again = () => q("UPDATE invite_state SET list_next_at = NULL").run();
export const withdraw = (email: string, e: TestEnv = env()) => call(`${A}/invites/${encodeURIComponent(email)}`, { method: "DELETE", as: ADMIN, json: {} }, e);
export const resend = (email: string, e: TestEnv = env()) => call(`${A}/invites/${encodeURIComponent(email)}/resend`, { method: "POST", as: ADMIN, json: {} }, e);
