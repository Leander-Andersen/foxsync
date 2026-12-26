import { foldAndDelete, recountProfiles } from "./fold";
import { step } from "./util";
import { planAccount, type ModelEvent, type ModelSnap, type Plan } from "./retention";
import { SETTINGS_STMTS, parseSettings, settingsStmts, type Loaded } from "./retentionConfig";
import { ALL_OFF, limitFor, rulesFor, unreadable, type Settings } from "./retentionSettings";

const PRUNE_BATCH = 100;
/**
 * One cron run's share, to stay inside the Worker's memory and subrequest limits: accounts looked at and snapshots
 * removed. The next run goes on after the last account looked at.
 */
const RUN_ACCOUNTS = 200;
const RUN_SNAPSHOTS = 2000;

/** What one account's plan is made from, besides the settings. */
export interface AccountData {
  used_bytes: number;
  snaps: ModelSnap[];
  events: ModelEvent[];
}

/**
 * The snapshots and reference rows of one account ("" = of no account). Versions of a profile that is being removed for
 * good are left out: purge.ts and startover.ts delete them.
 */
function dataStmts(env: Env, accountId: string): D1PreparedStatement[] {
  // separate conditions so that one account's load goes through the indexes instead of reading every account's rows
  const mine = accountId === "" ? "p.account_id IS NULL AND ?1 = ''" : "p.account_id = ?1";
  const kept = `${mine} AND NOT EXISTS (SELECT 1 FROM removed_profiles r WHERE r.id = s.profile_id)`;
  return [
    env.DB.prepare("SELECT used_bytes FROM accounts WHERE id = ?1").bind(accountId),
    env.DB.prepare(
      `SELECT s.id AS id, s.profile_id AS profile_id, s.layer AS layer, s.created_at AS created_at, s.ref_parent AS ref_parent,
              s.ref_base AS ref_base, s.manifest_blob AS manifest_blob, COALESCE(mb.size, 0) AS manifest_size,
              EXISTS (SELECT 1 FROM layer_heads h WHERE h.snapshot_id = s.id) AS head,
              EXISTS (SELECT 1 FROM device_bases b JOIN devices d ON d.id = b.device_id
                       WHERE b.snapshot_id = s.id AND d.revoked_at IS NULL) AS pinned
         FROM snapshots s LEFT JOIN profiles p ON p.id = s.profile_id LEFT JOIN blobs mb ON mb.id = s.manifest_blob
        WHERE ${kept}`,
    ).bind(accountId),
    env.DB.prepare(
      `SELECT e.snapshot_id AS snapshot_id, e.blob_id AS blob_id, e.dead AS dead, COALESCE(b.size, 0) AS size
         FROM snapshot_blobs e JOIN snapshots s ON s.id = e.snapshot_id LEFT JOIN profiles p ON p.id = s.profile_id
         LEFT JOIN blobs b ON b.id = e.blob_id AND e.dead = 0
        WHERE ${kept}`,
    ).bind(accountId),
  ];
}

function parseData(results: D1Result[]): AccountData {
  const [a, s, e] = results.map((r) => r.results);
  const snaps = (s as (Omit<ModelSnap, "head" | "pinned"> & { head: number; pinned: number })[]).map((r) => ({ ...r, head: !!r.head, pinned: !!r.pinned }));
  return { used_bytes: (a as { used_bytes: number }[])[0]?.used_bytes ?? 0, snaps, events: e as ModelEvent[] };
}

export async function loadData(env: Env, accountId: string): Promise<AccountData> {
  return parseData(await env.DB.batch(dataStmts(env, accountId)));
}

/**
 * THE plan of one account under some settings. The nightly prune deletes what this returns, and every preview counts
 * what this returns, so they cannot say different things. `frozen`, or a setting that cannot be read: keep everything.
 */
export function planOne(data: AccountData, s: Settings, accountId: string, frozen: boolean): Plan {
  const keepAll = frozen || unreadable(s, accountId);
  return planAccount(
    data.snaps,
    data.events,
    keepAll ? { ...ALL_OFF } : (profileId) => rulesFor(s, accountId, profileId).rules,
    keepAll || accountId === "" ? null : limitFor(s, accountId).limit,
    data.used_bytes,
  );
}

export const planned = (p: Plan): string[] => [...p.retentionRemove, ...p.limitRemove];

export interface PruneResult {
  retention: number;
  limit: number;
  accounts: number;
}

/** Apply a plan: fold-and-delete in small batches, oldest first (at most `max`), then recount the touched profiles. */
async function apply(env: Env, data: AccountData, plan: Plan, max = Infinity): Promise<PruneResult> {
  const res: PruneResult = { retention: 0, limit: 0, accounts: 0 };
  const ids = planned(plan).slice(0, max);
  if (ids.length === 0) return res;
  res.accounts++;
  const profileOf = new Map(data.snaps.map((s) => [s.id, s.profile_id]));
  const touched = new Set<string>();
  for (let i = 0; i < ids.length; i += PRUNE_BATCH) {
    const chunk = ids.slice(i, i + PRUNE_BATCH);
    const n = await foldAndDelete(env, chunk);
    for (const id of chunk) touched.add(profileOf.get(id)!);
    // foldAndDelete skips heads and reported bases; the plan never names one, so n < chunk.length only when a head moved meanwhile
    const fromRetention = Math.max(0, Math.min(chunk.length, plan.retentionRemove.length - i));
    res.retention += Math.min(n, fromRetention);
    res.limit += Math.max(0, n - fromRetention);
  }
  await recountProfiles(env, touched);
  return res;
}

/** Settings and versions of one account, read in one transaction: a change saved meanwhile is in both or in neither. */
async function loadAccount(env: Env, accountId: string): Promise<Loaded & { data: AccountData; orphanHold: number }> {
  const res = await env.DB.batch([
    ...settingsStmts(env, accountId),
    env.DB.prepare("SELECT value FROM server_settings WHERE key = 'prune_hold_orphans'"),
    ...dataStmts(env, accountId),
  ]);
  const hold = (res[SETTINGS_STMTS]!.results[0] as { value: string } | undefined)?.value;
  return {
    ...parseSettings(res.slice(0, SETTINGS_STMTS)),
    orphanHold: hold === undefined ? 0 : Number(hold) || 0,
    data: parseData(res.slice(SETTINGS_STMTS + 1)),
  };
}

/**
 * The retention pass of the daily cron (DESIGN sections 34 and 97): per account, the keep-* rules first, then, while the
 * account is still over its storage limit, the oldest prunable snapshots. Returns how many snapshots were removed.
 * Without an account id the accounts are taken one at a time (one model in memory), starting after the cursor. An
 * account whose settings were tightened less than a day ago is left for a later run.
 * Blob rows and R2 objects are not touched here: gcBlobs collects whatever no snapshot references any more.
 */
export async function pruneSnapshots(env: Env, now: number, accountId: string | null = null, run: { accounts?: number; snapshots?: number } = {}): Promise<number> {
  const one = async (id: string, max: number) => {
    const l = await loadAccount(env, id);
    const hold = id === "" ? l.orphanHold : (l.settings.accounts.get(id)?.hold_until ?? 0);
    if (hold > now) return 0;
    const r = await apply(env, l.data, planOne(l.data, l.settings, id, l.meta.get(id)?.frozen ?? false), max);
    return r.retention + r.limit;
  };
  if (accountId !== null) return one(accountId, Infinity);

  const cursor = await env.DB.prepare("SELECT value FROM server_settings WHERE key = 'prune_cursor'").first<{ value: string }>();
  // "" stands for the snapshots of no account
  const { results } = await env.DB.prepare("SELECT id FROM (SELECT id FROM accounts UNION ALL SELECT '') ORDER BY (id <= ?1), id LIMIT ?2")
    .bind(cursor?.value ?? "", run.accounts ?? RUN_ACCOUNTS)
    .all<{ id: string }>();
  let left = run.snapshots ?? RUN_SNAPSHOTS;
  let total = 0;
  for (const { id } of results) {
    if (left <= 0) break;
    // saved first: an account that kills the whole run does not stop the others next time
    await env.DB.prepare(
      `INSERT INTO server_settings (key, value, updated_at) VALUES ('prune_cursor', ?1, ?2)
       ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
    )
      .bind(id, Date.now())
      .run();
    const n = await step(`prune of account ${id || "(none)"}`, () => one(id, left), 0);
    total += n;
    left -= n;
  }
  return total;
}

/**
 * Prune one account now (the admin's "run cleanup now"), with the split between the two steps. The one-day wait after a
 * tightening does not hold it back: the caller asks first.
 */
export async function pruneAccount(env: Env, accountId: string): Promise<PruneResult & { before: number; projected: number }> {
  const l = await loadAccount(env, accountId);
  const plan = planOne(l.data, l.settings, accountId, l.meta.get(accountId)?.frozen ?? false);
  const r = await apply(env, l.data, plan);
  return { ...r, before: plan.usedBytes, projected: plan.projectedBytes };
}
