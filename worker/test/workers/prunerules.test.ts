// Going back from a newer foxsync: while server_settings says `prune_rules` is newer than this Worker knows, nothing is
// cleaned up, neither by the nightly run nor by "Clean up now", and computers go on syncing.
import { env } from "cloudflare:workers";
import { afterEach, describe, expect, it, vi } from "vitest";
import { pruneSnapshots } from "../../src/prune";
import { runCron } from "../../src/gc";
import { ADMIN, call, enrollDevice, ensureAccount, freshEmail, jsonOf, newProfile, putBlob, type Dev } from "./helpers";

const DAY = 86_400_000;
const MESSAGE = "A newer foxsync set the backup rules; nothing is cleaned up until this server is updated";
const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);

async function commit(d: Dev, pid: string, base: string | null) {
  const manifest = await putBlob(d, new Uint8Array(64));
  return call(`/api/profiles/${pid}/layers/common/commits`, {
    method: "POST",
    token: d.access,
    json: { base, manifest_blob: manifest, size: 1, blobs: [await putBlob(d, new Uint8Array(1000)), manifest] },
  });
}

/** An account that keeps only its newest version, with `n` of them a week apart. */
async function account(n = 4) {
  const email = freshEmail("guard");
  const dev = await enrollDevice("d", email);
  const acc = await ensureAccount(email);
  const pid = await newProfile(dev);
  let base: string | null = null;
  const snaps: string[] = [];
  for (let i = 0; i < n; i++) snaps.push((base = (await jsonOf(await commit(dev, pid, base))).id));
  for (let i = 0; i < n; i++) await q("UPDATE snapshots SET created_at = ?1 WHERE id = ?2", Date.now() - (n - i) * 7 * DAY, snaps[i]).run();
  await q("INSERT INTO account_retention (account_id, keep_last, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly, updated_at) VALUES (?1,1,0,0,0,0,0,1)", acc).run();
  return { dev, acc, pid, head: snaps[n - 1]! };
}

const mark = (value: unknown) => q("INSERT OR REPLACE INTO server_settings (key, value, updated_at) VALUES ('prune_rules', ?1, 1)", value).run();
const count = async (pid: string) => (await q("SELECT COUNT(*) AS n FROM snapshots WHERE profile_id = ?1", pid).first<{ n: number }>())!.n;
const cleanup = (acc: string) => call(`/app/api/admin/accounts/${acc}/cleanup`, { method: "POST", as: ADMIN, json: {} });

afterEach(async () => {
  await q("DELETE FROM server_settings WHERE key IN ('prune_rules', 'prune_cursor')").run();
});

describe("rules set by a newer foxsync", () => {
  it.each(["3", "7", "", "two", "1.5", "-1", "99999"])("prune_rules %j: nothing is pruned, and the admin page is told why", async (value) => {
    const s = await account();
    await mark(value);
    const log = vi.spyOn(console, "log");
    await runCron(env, Date.now());
    expect(await pruneSnapshots(env, Date.now(), s.acc)).toBe(0);
    expect(log.mock.calls.filter((c) => String(c[0]).includes("prune_skipped")).length).toBe(2); // once per run, not per account
    log.mockRestore();
    const r = await cleanup(s.acc);
    expect(r.status).toBe(409);
    expect(await jsonOf(r)).toEqual({ error: { code: "newer_rules", message: MESSAGE } });
    expect(await count(s.pid)).toBe(4);
  });

  it.each([null, "0", "1", "2"])("prune_rules %j (absent or known): cleaned up as before", async (value) => {
    const s = await account();
    if (value !== null) await mark(value);
    expect((await cleanup(s.acc)).status).toBe(200);
    expect(await count(s.pid)).toBe(1);
  });

  it("computers go on syncing; an account at its storage limit is refused, as nothing is freed", async () => {
    const s = await account();
    await mark("3");
    const up = await commit(s.dev, s.pid, s.head);
    expect(up.status).toBe(201);
    await q("UPDATE accounts SET quota_bytes = used_bytes WHERE id = ?1", s.acc).run();
    await runCron(env, Date.now());
    const full = await call(`/api/blobs/${"ab".repeat(32)}`, { method: "PUT", token: s.dev.access, body: new Uint8Array(1000) });
    expect([full.status, (await jsonOf(full)).error]).toEqual([429, "quota_exceeded"]);
  });
});
