import type { UserCtx } from "./auth";
import { gcBlobs } from "./gc";
import { loadModels, planAll, pruneAccount } from "./prune";
import { recomputeAccountStmt } from "./quota";
import { BUILTIN_LIMIT_BYTES, BUILTIN_RULES, MAX_LIMIT_BYTES, MAX_RULE, MIN_LIMIT_BYTES, RULE_KEYS, fullBy } from "./retention";
import {
  loadDefaults,
  loadRuleOverrides,
  parseDefault,
  parseOverrides,
  type Override,
} from "./retentionConfig";
import { growthPerDay, recordUsageDaily } from "./usageDaily";
import { HttpError, auditStmt, bad, json, parseUlid, readJson } from "./util";
import { NEWER_RULES_MESSAGE, rulesTooNew } from "./prunerules";

/** GET /app/api/admin/retention: the environment default and every account's stored override. */
export async function getRetention(env: Env): Promise<Response> {
  const [def, ovs, accs] = await Promise.all([
    loadDefaults(env),
    loadRuleOverrides(env),
    env.DB.prepare("SELECT id, name, used_bytes, quota_bytes FROM accounts ORDER BY created_at, id LIMIT 500").all<{
      id: string;
      name: string;
      used_bytes: number;
      quota_bytes: number | null;
    }>(),
  ]);
  return json({
    default: { rules: def.rules, limit_bytes: def.limit_bytes },
    stored: def.stored,
    builtin: { rules: BUILTIN_RULES, limit_bytes: BUILTIN_LIMIT_BYTES },
    bounds: { max_rule: MAX_RULE, min_limit_bytes: MIN_LIMIT_BYTES, max_limit_bytes: MAX_LIMIT_BYTES },
    accounts: accs.results.map((a) => ({
      id: a.id,
      name: a.name,
      used_bytes: a.used_bytes,
      override: { rules: ovs.get(a.id) ?? Object.fromEntries(RULE_KEYS.map((k) => [k, null])), limit_bytes: a.quota_bytes },
    })),
  });
}

/**
 * POST /app/api/admin/retention/preview: what the policy in the body would do if applied now. Read-only: it only
 * runs SELECTs (three batched statements for the reference model, two for the growth history).
 * Body: { default?: {keep_*, limit_bytes}, overrides?: { <account id>: {keep_*?: n|null, limit_bytes?: n|null} } }.
 * A missing default is the stored one; an override entry replaces the stored override of that account as a whole.
 */
export async function previewRetention(req: Request, env: Env, now = Date.now()): Promise<Response> {
  const body = await readJson(req);
  const stored = await loadDefaults(env);
  const def = body.default === undefined ? stored : parseDefault(body.default);
  const overrides = parseOverrides(body.overrides);
  const [storedOv, models, growth] = await Promise.all([loadRuleOverrides(env), loadModels(env, null), growthPerDay(env, now)]);
  const plans = planAll(models, def, storedOv, overrides).filter((p) => p.account.id !== "");
  const accounts = plans.map(({ account, policy, plan }) => {
    const perDay = growth.get(account.id) ?? 0;
    return {
      account_id: account.id,
      name: account.name,
      used_bytes: plan.usedBytes,
      projected_bytes: plan.projectedBytes,
      head_bytes: Math.min(plan.headBytes, plan.usedBytes),
      freed_bytes: plan.usedBytes - plan.projectedBytes,
      limit_bytes: policy.limit_bytes,
      rules: policy.rules,
      snapshots_now: plan.snapshotsBefore,
      snapshots_after: plan.snapshotsAfter,
      removed_by_rules: plan.retentionRemove.length,
      removed_by_limit: plan.limitRemove.length,
      growth_bytes_per_day: Math.round(perDay),
      full_by: fullBy(plan.projectedBytes, policy.limit_bytes, perDay, now),
    };
  });
  return json({
    generated_at: now,
    accounts,
    totals: {
      snapshots_removed: accounts.reduce((n, a) => n + a.snapshots_now - a.snapshots_after, 0),
      freed_bytes: accounts.reduce((n, a) => n + a.freed_bytes, 0),
    },
  });
}

/** PUT /app/api/admin/retention: store the environment default and the overrides of the accounts named in the body. */
export async function putRetention(req: Request, env: Env, actor: UserCtx): Promise<Response> {
  const body = await readJson(req);
  if (body.default === undefined) bad("invalid_default");
  const def = parseDefault(body.default);
  const overrides = parseOverrides(body.overrides);
  if (overrides.size) {
    const { results } = await env.DB.prepare("SELECT id FROM accounts WHERE id IN (SELECT value FROM json_each(?1))")
      .bind(JSON.stringify([...overrides.keys()]))
      .all<{ id: string }>();
    if (results.length !== overrides.size) throw new HttpError(404, "account_not_found");
  }
  const now = Date.now();
  const r = def.rules;
  const stmts: D1PreparedStatement[] = [
    env.DB.prepare(
      `INSERT INTO retention_settings (id, keep_last, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly, storage_limit_bytes, updated_at, updated_by)
       VALUES (1, ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9)
       ON CONFLICT (id) DO UPDATE SET keep_last = ?1, keep_hourly = ?2, keep_daily = ?3, keep_weekly = ?4, keep_monthly = ?5,
         keep_yearly = ?6, storage_limit_bytes = ?7, updated_at = ?8, updated_by = ?9`,
    ).bind(r.keep_last, r.keep_hourly, r.keep_daily, r.keep_weekly, r.keep_monthly, r.keep_yearly, def.limit_bytes, now, actor.email),
  ];
  for (const [id, o] of overrides) stmts.push(...overrideStmts(env, id, o, now, actor.email));
  stmts.push(
    auditStmt(env, actor.email, "retention.update", "global", {
      default: { ...def.rules, limit_bytes: def.limit_bytes },
      overrides: Object.fromEntries([...overrides].map(([id, o]) => [id, { ...o.rules, limit_bytes: o.limit_bytes }])),
    }),
  );
  await env.DB.batch(stmts);
  return json({ ok: true });
}

function overrideStmts(env: Env, id: string, o: Override, now: number, by: string): D1PreparedStatement[] {
  const r = o.rules;
  const any = RULE_KEYS.some((k) => r[k] !== null);
  return [
    any
      ? env.DB.prepare(
          `INSERT OR REPLACE INTO account_retention (account_id, keep_last, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly, updated_at, updated_by)
           VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9)`,
        ).bind(id, r.keep_last, r.keep_hourly, r.keep_daily, r.keep_weekly, r.keep_monthly, r.keep_yearly, now, by)
      : env.DB.prepare("DELETE FROM account_retention WHERE account_id = ?1").bind(id),
    env.DB.prepare("UPDATE accounts SET quota_bytes = ?2 WHERE id = ?1").bind(id, o.limit_bytes),
  ];
}

/** POST /app/api/admin/accounts/:id/cleanup: prune (rules, then limit) and collect blobs for one account now. */
export async function cleanupAccount(env: Env, actor: UserCtx, rawId: string): Promise<Response> {
  const id = parseUlid(rawId);
  if (!(await env.DB.prepare("SELECT 1 AS x FROM accounts WHERE id = ?1").bind(id).first())) throw new HttpError(404, "account_not_found");
  // an error object with its own words: the page shows them as they are (prunerules.ts)
  if (await rulesTooNew(env)) {
    console.log(JSON.stringify({ event: "cleanup_skipped", why: NEWER_RULES_MESSAGE }));
    return json({ error: { code: "newer_rules", message: NEWER_RULES_MESSAGE } }, 409);
  }
  const now = Date.now();
  await recomputeAccountStmt(env, id).run(); // plan against the true byte count
  const before = (await env.DB.prepare("SELECT used_bytes AS n FROM accounts WHERE id = ?1").bind(id).first<{ n: number }>())!.n;
  const pruned = await pruneAccount(env, id);
  const blobsDeleted = await gcBlobs(env, now);
  await recomputeAccountStmt(env, id).run();
  const after = (await env.DB.prepare("SELECT used_bytes AS n FROM accounts WHERE id = ?1").bind(id).first<{ n: number }>())!.n;
  await recordUsageDaily(env, now);
  const out = {
    snapshots_removed: pruned.retention + pruned.limit,
    removed_by_rules: pruned.retention,
    removed_by_limit: pruned.limit,
    blobs_deleted: blobsDeleted,
    bytes_before: before,
    bytes_after: after,
  };
  await auditStmt(env, actor.email, "retention.cleanup", id, out).run();
  return json({ ok: true, ...out });
}
