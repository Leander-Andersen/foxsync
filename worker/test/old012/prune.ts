// prune.ts as 0.12.0-b.7 has it (the guard of prunerules.ts included): what runs after going back from 0.13.
import { foldAndDelete, recountProfiles } from "../../src/fold";
import { step } from "../../src/util";
import { planAccount, type ModelEvent, type ModelSnap, type Plan } from "./retention";
import { effective, loadDefaults, loadRuleOverrides, type Override, type Policy, type RuleOverride } from "./retentionConfig";
import { NEWER_RULES_MESSAGE, rulesTooNew } from "./prunerules";

const PRUNE_BATCH = 100;
/**
 * One cron run's share, to stay inside the Worker's memory and subrequest limits: accounts looked at and snapshots
 * removed. The next run goes on after the last account looked at.
 */
const RUN_ACCOUNTS = 200;
const RUN_SNAPSHOTS = 2000;

/** Accounts a pass looks at. `override` replaces the stored override (the preview); absent = use what is stored. */
export interface AccountRow {
  id: string;
  name: string;
  used_bytes: number;
  quota_bytes: number | null;
}

/** Everything one account's plan needs, read in a handful of statements for all accounts at once. */
export interface Models {
  accounts: AccountRow[];
  /** "" holds snapshots whose profile has no account (legacy rows): default rules, no limit */
  snaps: Map<string, ModelSnap[]>;
  events: Map<string, ModelEvent[]>;
}

/**
 * Load the reference model of one account ("" = the snapshots of no account), or of every account (null). Batched: one statement for the
 * accounts, one for the snapshots, one for the reference rows (with blob sizes). No per-account round trips.
 */
export async function loadModels(env: Env, accountId: string | null): Promise<Models> {
  // separate conditions so that one account's load goes through the indexes instead of reading every account's rows
  const mine = accountId === null ? "?1 IS NULL" : accountId === "" ? "p.account_id IS NULL AND ?1 = ''" : "p.account_id = ?1";
  const [a, s, e] = await env.DB.batch([
    env.DB.prepare(
      "SELECT id, name, used_bytes, quota_bytes FROM accounts WHERE (?1 IS NULL OR id = ?1) ORDER BY created_at, id LIMIT 500",
    ).bind(accountId),
    env.DB.prepare(
      `SELECT s.id AS id, s.profile_id AS profile_id, s.layer AS layer, s.created_at AS created_at, s.ref_parent AS ref_parent,
              s.ref_base AS ref_base, s.manifest_blob AS manifest_blob, COALESCE(mb.size, 0) AS manifest_size,
              COALESCE(p.account_id, '') AS account_id,
              EXISTS (SELECT 1 FROM layer_heads h WHERE h.snapshot_id = s.id) AS head,
              EXISTS (SELECT 1 FROM device_bases b JOIN devices d ON d.id = b.device_id
                       WHERE b.snapshot_id = s.id AND d.revoked_at IS NULL) AS pinned
         FROM snapshots s LEFT JOIN profiles p ON p.id = s.profile_id LEFT JOIN blobs mb ON mb.id = s.manifest_blob
        WHERE ${mine}`,
    ).bind(accountId),
    env.DB.prepare(
      `SELECT e.snapshot_id AS snapshot_id, e.blob_id AS blob_id, e.dead AS dead, COALESCE(b.size, 0) AS size,
              COALESCE(p.account_id, '') AS account_id
         FROM snapshot_blobs e JOIN snapshots s ON s.id = e.snapshot_id LEFT JOIN profiles p ON p.id = s.profile_id
         LEFT JOIN blobs b ON b.id = e.blob_id AND e.dead = 0
        WHERE ${mine}`,
    ).bind(accountId),
  ]);
  const snaps = new Map<string, ModelSnap[]>();
  for (const r of (s?.results ?? []) as (Omit<ModelSnap, "head" | "pinned"> & { account_id: string; head: number; pinned: number })[]) {
    const snap: ModelSnap = { ...r, head: !!r.head, pinned: !!r.pinned };
    const l = snaps.get(r.account_id);
    if (l) l.push(snap);
    else snaps.set(r.account_id, [snap]);
  }
  const events = new Map<string, ModelEvent[]>();
  for (const r of (e?.results ?? []) as (ModelEvent & { account_id: string })[]) {
    const l = events.get(r.account_id);
    if (l) l.push(r);
    else events.set(r.account_id, [r]);
  }
  return { accounts: (a?.results ?? []) as unknown as AccountRow[], snaps, events };
}

/** The policy an account gets: its stored rule override and quota_bytes over the default, both replaceable (preview). */
export function policyOf(def: Policy, a: AccountRow, stored: Map<string, RuleOverride>, override?: Override): Policy {
  if (override) return effective(def, override.rules, override.limit_bytes);
  return effective(def, stored.get(a.id), a.quota_bytes);
}

export interface AccountPlan {
  account: AccountRow;
  policy: Policy;
  plan: Plan;
}

/** Plan every account in `models` (plus legacy account-less snapshots with the default rules and no limit). */
export function planAll(models: Models, def: Policy, stored: Map<string, RuleOverride>, overrides: Map<string, Override> = new Map()): AccountPlan[] {
  const out: AccountPlan[] = [];
  for (const a of models.accounts) {
    const policy = policyOf(def, a, stored, overrides.get(a.id));
    const plan = planAccount(models.snaps.get(a.id) ?? [], models.events.get(a.id) ?? [], policy.rules, policy.limit_bytes, a.used_bytes);
    out.push({ account: a, policy, plan });
  }
  const orphan = models.snaps.get("");
  if (orphan) {
    const account: AccountRow = { id: "", name: "", used_bytes: 0, quota_bytes: null };
    const policy: Policy = { rules: def.rules, limit_bytes: def.limit_bytes };
    out.push({ account, policy, plan: planAccount(orphan, models.events.get("") ?? [], def.rules, null, 0) });
  }
  return out;
}

export interface PruneResult {
  retention: number;
  limit: number;
  accounts: number;
}

/** Apply plans: fold-and-delete in small batches, oldest first (at most `max` per plan), then recount the touched profiles. */
async function apply(env: Env, models: Models, plans: AccountPlan[], max = Infinity): Promise<PruneResult> {
  const profileOf = new Map<string, string>();
  for (const l of models.snaps.values()) for (const s of l) profileOf.set(s.id, s.profile_id);
  const touched = new Set<string>();
  const res: PruneResult = { retention: 0, limit: 0, accounts: 0 };
  for (const { plan } of plans) {
    const ids = [...plan.retentionRemove, ...plan.limitRemove].slice(0, max);
    if (ids.length === 0) continue;
    res.accounts++;
    for (let i = 0; i < ids.length; i += PRUNE_BATCH) {
      const chunk = ids.slice(i, i + PRUNE_BATCH);
      const n = await foldAndDelete(env, chunk);
      for (const id of chunk) touched.add(profileOf.get(id)!);
      // foldAndDelete skips heads and reported bases; the plan never names one, so n < chunk.length only when a head moved meanwhile
      const fromRetention = Math.max(0, Math.min(chunk.length, plan.retentionRemove.length - i));
      res.retention += Math.min(n, fromRetention);
      res.limit += Math.max(0, n - fromRetention);
    }
  }
  await recountProfiles(env, touched);
  return res;
}

/**
 * The retention pass of the daily cron (DESIGN section 34): per account, the keep-* rules first, then, while the
 * account is still over its storage limit, the oldest prunable snapshots. Returns how many snapshots were removed.
 * Without an account id the accounts are taken one at a time (one model in memory), starting after the cursor.
 * Blob rows and R2 objects are not touched here: gcBlobs collects whatever no snapshot references any more.
 */
export async function pruneSnapshots(env: Env, _now: number, accountId: string | null = null, run: { accounts?: number; snapshots?: number } = {}): Promise<number> {
  if (await rulesTooNew(env)) {
    console.log(JSON.stringify({ event: "prune_skipped", why: NEWER_RULES_MESSAGE }));
    return 0;
  }
  const [def, stored] = await Promise.all([loadDefaults(env), loadRuleOverrides(env)]);
  const one = async (id: string, max: number) => {
    const models = await loadModels(env, id);
    const r = await apply(env, models, planAll(models, def, stored), max);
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

/** Same as pruneSnapshots for one account, with the split between the two steps (the admin "run cleanup now"). */
export async function pruneAccount(env: Env, accountId: string): Promise<PruneResult & { before: number; projected: number }> {
  const [def, stored, models] = await Promise.all([loadDefaults(env), loadRuleOverrides(env), loadModels(env, accountId)]);
  const plans = planAll(models, def, stored).filter((p) => p.account.id === accountId);
  const r = await apply(env, models, plans);
  return { ...r, before: plans[0]?.plan.usedBytes ?? 0, projected: plans[0]?.plan.projectedBytes ?? 0 };
}
