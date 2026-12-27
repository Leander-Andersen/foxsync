// Shared by the tests of DESIGN section 95 (account-delete-*.test.ts).
import { env } from "cloudflare:workers";
import { expect } from "vitest";
import { advanceDeletion } from "../../src/accountDelete";
import { blobKey } from "../../src/util";
import { ADMIN, call, jsonOf, randHex, type Dev } from "./helpers";

export const A = "/app/api/admin";
export const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);
export const count = async (sql: string, ...v: unknown[]) => (await q(sql, ...v).first<{ n: number }>())!.n;
export const run = (sql: string, ...v: unknown[]) => q(sql, ...v).run();
export const del = (acc: string, confirm: unknown, as = ADMIN) => call(`${A}/accounts/${acc}/delete`, { method: "POST", as, json: { confirm } });
export async function begin(acc: string, confirm: string): Promise<string> {
  const r = await del(acc, confirm);
  expect(r.status).toBe(202);
  return (await jsonOf(r)).deletion_id;
}
export const state = async (id: string) => q("SELECT * FROM account_deletions WHERE id = ?1", id).first<any>();
export const go = (id: string, e: Env = env as unknown as Env) => advanceDeletion(e, id, Date.now() + 60_000);
export async function due(id: string) {
  await run("UPDATE account_deletions SET not_before = 0, lease_until = NULL, next_at = NULL WHERE id = ?1", id);
}
/** both rounds */
export async function whole(id: string) {
  await go(id);
  await due(id);
  await go(id);
  expect((await state(id)).state).toBe("done");
}
export async function put(dev: Dev, id = randHex(), data = crypto.getRandomValues(new Uint8Array(64))) {
  const r = await call(`/api/blobs/${id}`, { method: "PUT", token: dev.access, body: data });
  expect([200, 201]).toContain(r.status);
  return id;
}
export async function commit(dev: Dev, pid: string, base: string | null, blobs: string[]): Promise<{ id: string; manifest: string }> {
  const manifest = await put(dev);
  const r = await call(`/api/profiles/${pid}/layers/common/commits`, { method: "POST", token: dev.access, json: { base, manifest_blob: manifest, size: 1, blobs } });
  expect(r.status).toBe(201);
  return { id: (await jsonOf(r)).id, manifest };
}
export const inR2 = async (ids: string[]) => (await Promise.all(ids.map((id) => env.BLOBS.head(blobKey(id))))).filter(Boolean).length;
const tables = async () =>
  (await env.DB.prepare("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE '\\_cf_%' ESCAPE '\\' AND name != 'd1_migrations'").all<{ name: string }>()).results.map((r) => r.name);
export async function naming(marks: string[]): Promise<string[]> {
  const out: string[] = [];
  for (const t of await tables())
    for (const row of (await env.DB.prepare(`SELECT * FROM ${t}`).all()).results) {
      const s = JSON.stringify(row);
      if (marks.some((m) => s.includes(m))) out.push(`${t} ${s}`);
    }
  return out.sort();
}

/** The merge of a Worker from before 0.13 (v0.12.0-b.6, admin.ts): it knows nothing of accounts being deleted. */
export async function oldMerge(source: string, target: string) {
  await env.DB.batch(
    [
      "UPDATE removed_profiles SET account_id = ?1 WHERE account_id = ?2",
      "UPDATE profiles SET account_id = ?1 WHERE account_id = ?2",
      "UPDATE devices SET account_id = ?1 WHERE account_id = ?2",
      "UPDATE identities SET account_id = ?1 WHERE account_id = ?2",
      "UPDATE account_keys SET account_id = ?1 WHERE account_id = ?2",
      "UPDATE key_endorsements SET account_id = ?1 WHERE account_id = ?2",
      "UPDATE enrollments SET account_id = ?1 WHERE account_id = ?2",
      "INSERT OR IGNORE INTO blob_owners (account_id, blob_id) SELECT ?1, blob_id FROM blob_owners WHERE account_id = ?2",
    ].map((sql) => q(sql, target, source)),
  );
  await run("DELETE FROM blob_owners WHERE account_id = ?1", source);
  await run("UPDATE accounts SET primary_key_id = (SELECT primary_key_id FROM accounts WHERE id = ?2) WHERE id = ?1 AND primary_key_id IS NULL", target, source);
  await run("DELETE FROM accounts WHERE id = ?1", source);
}
