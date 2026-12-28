import { slopePerDay } from "./retention";
import { utcDay } from "./quota";

const DAY_MS = 86_400_000;
const BACKFILL_DAYS = 90;
const KEEP_DAYS = 400;
export const GROWTH_WINDOW_DAYS = 14;

/** Cron: one row per account for today (upsert, so a second run the same day just refreshes it). Old rows are dropped. */
export async function recordUsageDaily(env: Env, now: number): Promise<void> {
  const day = utcDay(now);
  await env.DB.batch([
    env.DB.prepare(
      `INSERT INTO usage_daily (account_id, day, used_bytes, snapshot_count)
       SELECT a.id, ?1, a.used_bytes,
              (SELECT COUNT(*) FROM snapshots s JOIN profiles p ON p.id = s.profile_id WHERE p.account_id = a.id)
         FROM accounts a WHERE a.deleting_at IS NULL
       ON CONFLICT (account_id, day) DO UPDATE SET used_bytes = excluded.used_bytes, snapshot_count = excluded.snapshot_count`,
    ).bind(day),
    env.DB.prepare("DELETE FROM usage_daily WHERE day < ?1").bind(day - KEEP_DAYS),
  ]);
}

/**
 * One-time backfill (the first cron after migration 0012): approximates the past BACKFILL_DAYS days from the blobs and
 * snapshots that still exist, by created_at. Blobs pruned since are not counted, so old days read low; the graph only
 * has to be non-empty on day one. Never overwrites a row that is already there.
 */
export async function backfillUsageDaily(env: Env, now: number): Promise<number> {
  const done = await env.DB.prepare("SELECT 1 AS x FROM gc_state WHERE name = 'usage_backfill_at'").first();
  if (done) return 0;
  const today = utcDay(now);
  const start = today - BACKFILL_DAYS;
  const [accs, baseB, dayB, baseS, dayS] = await env.DB.batch([
    env.DB.prepare("SELECT id, created_at FROM accounts"),
    env.DB.prepare(
      "SELECT o.account_id AS a, SUM(b.size) AS n FROM blob_owners o JOIN blobs b ON b.id = o.blob_id WHERE b.created_at < ?1 GROUP BY o.account_id",
    ).bind(start * DAY_MS),
    env.DB.prepare(
      `SELECT o.account_id AS a, CAST(b.created_at / ${DAY_MS} AS INTEGER) AS d, SUM(b.size) AS n FROM blob_owners o JOIN blobs b ON b.id = o.blob_id
        WHERE b.created_at >= ?1 AND b.created_at < ?2 GROUP BY o.account_id, d`,
    ).bind(start * DAY_MS, today * DAY_MS),
    env.DB.prepare(
      "SELECT p.account_id AS a, COUNT(*) AS n FROM snapshots s JOIN profiles p ON p.id = s.profile_id WHERE s.created_at < ?1 GROUP BY p.account_id",
    ).bind(start * DAY_MS),
    env.DB.prepare(
      `SELECT p.account_id AS a, s.created_at / ${DAY_MS} AS d, COUNT(*) AS n FROM snapshots s JOIN profiles p ON p.id = s.profile_id
        WHERE s.created_at >= ?1 AND s.created_at < ?2 GROUP BY p.account_id, d`,
    ).bind(start * DAY_MS, today * DAY_MS),
  ]);
  type R = { a: string; d?: number; n: number };
  const base = (rs: unknown) => new Map(((rs as R[]) ?? []).map((r) => [r.a, r.n]));
  const perDay = (rs: unknown) => {
    const m = new Map<string, Map<number, number>>();
    for (const r of (rs as R[]) ?? []) {
      let x = m.get(r.a);
      if (!x) m.set(r.a, (x = new Map()));
      x.set(r.d!, r.n);
    }
    return m;
  };
  const bb = base(baseB?.results);
  const bs = base(baseS?.results);
  const db = perDay(dayB?.results);
  const ds = perDay(dayS?.results);
  let rows = 0;
  const stmts: D1PreparedStatement[] = [];
  for (const a of (accs?.results ?? []) as { id: string; created_at: number }[]) {
    let bytes = bb.get(a.id) ?? 0;
    let count = bs.get(a.id) ?? 0;
    const first = Math.max(start, utcDay(a.created_at));
    const out: [string, number, number, number][] = [];
    for (let d = start; d < today; d++) {
      bytes += db.get(a.id)?.get(d) ?? 0;
      count += ds.get(a.id)?.get(d) ?? 0;
      if (d >= first) out.push([a.id, d, bytes, count]);
    }
    if (out.length === 0) continue;
    rows += out.length;
    stmts.push(
      env.DB.prepare(
        `INSERT OR IGNORE INTO usage_daily (account_id, day, used_bytes, snapshot_count)
         SELECT json_extract(value, '$[0]'), json_extract(value, '$[1]'), json_extract(value, '$[2]'), json_extract(value, '$[3]') FROM json_each(?1)`,
      ).bind(JSON.stringify(out)),
    );
  }
  stmts.push(env.DB.prepare("INSERT OR REPLACE INTO gc_state (name, value) VALUES ('usage_backfill_at', ?1)").bind(now));
  for (let i = 0; i < stmts.length; i += 40) await env.DB.batch(stmts.slice(i, i + 40));
  return rows;
}

/**
 * Growth per account in bytes per day: a least-squares fit over the last 14 usage_daily points; with fewer than two
 * points, the bytes of new blobs of the last 14 days divided by 14. Never negative. Two statements for all accounts.
 */
export async function growthPerDay(env: Env, now: number, onlyAccount?: string): Promise<Map<string, number>> {
  const since = utcDay(now) - GROWTH_WINDOW_DAYS;
  // with onlyAccount (the signed-in user's own account) both statements are limited to that account; ?3 = '' means all
  const acc = onlyAccount ?? "";
  const points = env.DB.prepare("SELECT account_id, day, used_bytes FROM usage_daily WHERE day >= ?1 AND (?2 = '' OR account_id = ?2) ORDER BY account_id, day").bind(since, acc);
  // reads every blob of the account: only for an account whose points do not say enough (the overview asks every 20 s)
  const blobs = env.DB.prepare(
    "SELECT o.account_id AS a, SUM(b.size) AS n FROM blob_owners o JOIN blobs b ON b.id = o.blob_id WHERE b.created_at >= ?1 AND (?2 = '' OR o.account_id = ?2) GROUP BY o.account_id",
  ).bind(now - GROWTH_WINDOW_DAYS * DAY_MS, acc);
  const [pts, all] = onlyAccount ? [await points.all()] : await env.DB.batch([points, blobs]);
  const by = new Map<string, { day: number; bytes: number }[]>();
  for (const r of (pts?.results ?? []) as { account_id: string; day: number; used_bytes: number }[]) {
    const l = by.get(r.account_id);
    if (l) l.push({ day: r.day, bytes: r.used_bytes });
    else by.set(r.account_id, [{ day: r.day, bytes: r.used_bytes }]);
  }
  const out = new Map<string, number>();
  for (const [id, l] of by) {
    const s = slopePerDay(l.slice(-GROWTH_WINDOW_DAYS));
    if (s !== null) out.set(id, Math.max(0, s));
  }
  const fresh = onlyAccount && !out.has(onlyAccount) ? await blobs.all() : all;
  for (const r of (fresh?.results ?? []) as { a: string; n: number }[]) {
    if (!out.has(r.a)) out.set(r.a, Math.max(0, r.n / GROWTH_WINDOW_DAYS));
  }
  return out;
}
