import { env } from "cloudflare:workers";
import { expect } from "vitest";
import { ADMIN, baseEnv, call, enrollDevice, ensureAccount, freshEmail, jsonOf, newProfile, putBlob, type Dev } from "./helpers";
export const DAY = 86_400_000, HOUR = 3_600_000, MIB = 1024 ** 2, GIB = 1024 ** 3;
export const A = "/app/api/admin", B = `${A}/backup`;
export const OFF = { keep_last: 0, keep_hourly: 0, keep_daily: 0, keep_weekly: 0, keep_monthly: 0, keep_yearly: 0 };
export const E = env as any;
export const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);
export const adm = (path: string, method = "GET", json?: unknown, e: any = baseEnv()) => call(path, { method, as: ADMIN, json }, e);
/** The body with the `confirm` of the refusal, as a page sends it after showing the numbers; unchanged when not asked. */
export const agreed = async (path: string, method: string, json: any) => {
  const r = await adm(path, method, { ...json, accept_deletions: false });
  const b = await jsonOf(r);
  return b.error === "would_delete" ? { ...json, accept_deletions: true, confirm: b.confirm } : json;
};
export const ok = async (path: string, method = "GET", json?: any, status = 200, e: any = baseEnv()) => {
  let r = await adm(path, method, json, e);
  let b = await jsonOf(r);
  if (b.error === "would_delete" && json?.accept_deletions && !json.confirm) {
    r = await adm(path, method, { ...json, confirm: b.confirm }, e);
    b = await jsonOf(r);
  }
  expect(r.status, `${method} ${path} ${JSON.stringify(b)}`).toBe(status);
  return b;
};
export async function commit(d: Dev, pid: string, base: string | null) {
  const manifest = await putBlob(d, new Uint8Array(64));
  const r = await call(`/api/profiles/${pid}/layers/common/commits`, { method: "POST", token: d.access,
    json: { base, manifest_blob: manifest, size: 1, blobs: [await putBlob(d, new Uint8Array(1000)), manifest] } });
  expect(r.status).toBe(201);
  return (await jsonOf(r)).id as string;
}
/** n versions, one a week, the newest a week old */
export async function history(dev: Dev, n: number, name: string) {
  const pid = await newProfile(dev, name);
  const snaps: string[] = [];
  let base: string | null = null;
  for (let i = 0; i < n; i++) snaps.push((base = await commit(dev, pid, base)));
  const now = Date.now();
  for (let i = 0; i < n; i++) await q("UPDATE snapshots SET created_at = ?1 WHERE id = ?2", now - (n - i) * 7 * DAY, snaps[i]).run();
  return { pid, snaps };
}
export async function account(n = 6, name = "Work") {
  const email = freshEmail("zz");
  const dev = await enrollDevice("d", email);
  const acc = await ensureAccount(email);
  return { email, dev, acc, ...(await history(dev, n, name)) };
}
export const count = async (pid: string) => (await q("SELECT COUNT(*) AS n FROM snapshots WHERE profile_id = ?1", pid).first<{ n: number }>())!.n;
export const hold = async (acc: string) => (await q("SELECT prune_hold_until AS t FROM accounts WHERE id = ?1", acc).first<{ t: number | null }>())!.t;
export const group = async (name: string, rules: Partial<typeof OFF>, limit: number | null = null) =>
  (await ok(`${B}/groups`, "POST", { name: `${name} ${Math.random()}`, rules: { ...OFF, ...rules }, limit_bytes: limit }, 201)) as { id: string; name: string; version: number };
export const setDef = (rules: Partial<typeof OFF>, limit = 20 * GIB, extra: object = { v: 2, accept_deletions: true }) =>
  ok(`${A}/retention`, "PUT", { default: { ...OFF, ...rules, limit_bytes: limit }, ...extra });
export const members = (gid: string, body: object) => ok(`${B}/groups/${gid}/members`, "POST", body);
/** `ms` pass: every wait and every "until" comes nearer by that much */
export const pass = (ms: number) => env.DB.batch([
  q("UPDATE accounts SET prune_hold_until = prune_hold_until - ?1", ms),
  q("UPDATE backup_changes SET until = until - ?1, at = at - ?1", ms),
]);
export const reset = () => env.DB.batch([
  q("DELETE FROM retention_settings"), q("DELETE FROM account_retention"), q("DELETE FROM backup_group_profiles"), q("DELETE FROM backup_groups"),
  q("DELETE FROM backup_changes"), q("UPDATE accounts SET backup_group_id = NULL, quota_bytes = NULL, prune_hold_until = NULL"),
  q("DELETE FROM server_settings WHERE key IN ('prune_cursor', 'prune_rules')"),
]);
/** The environment, with `hook` run once around the first D1 batch of `size` statements. */
export function hooked(size: number, when: "before" | "after", hook: () => Promise<unknown>) {
  let done = false;
  const DB = new Proxy(env.DB, {
    get(t, k) {
      if (k === "batch") return async (s: D1PreparedStatement[]) => {
        if (done || s.length !== size) return t.batch(s);
        done = true;
        if (when === "before") await hook();
        const r = await t.batch(s);
        if (when === "after") await hook();
        return r;
      };
      const v = Reflect.get(t, k);
      return typeof v === "function" ? v.bind(t) : v;
    },
  });
  const e = new Proxy(baseEnv() as object, { get: (t, k) => (k === "DB" ? DB : Reflect.get(t, k)) });
  return { e, ran: () => done };
}
