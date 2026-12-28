import { asAdmin } from "./admins";
import { saveChange } from "./backupGroups";
import { gcBlobs } from "./gc";
import { accountStorage, loadData, planOne, pruneAccount, rulesTooNew } from "./prune";
import { recomputeAccountStmt } from "./quota";
import { BUILTIN_LIMIT_BYTES, BUILTIN_RULES, MAX_LIMIT_BYTES, MAX_RULE, MIN_LIMIT_BYTES, RULE_KEYS, fullBy } from "./retention";
import { loadDefaults, loadRuleOverrides, loadSettings, parseDefault, parseOverrides } from "./retentionConfig";
import { apply, limitFor, rulesFor } from "./retentionSettings";
import { growthPerDay, recordUsageDaily } from "./usageDaily";
import { HttpError, auditStmt, bad, json, parseUlid, readJson } from "./util";
import { NEWER_RULES_MESSAGE } from "./waiting";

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
 * POST /app/api/admin/retention/preview: what the policy in the body would do if applied now. Read-only, one account's
 * versions in memory at a time, with the same plan the nightly run makes (planOne).
 * Body: { default?: {keep_*, limit_bytes}, overrides?: { <account id>: {keep_*?: n|null, limit_bytes?: n|null} } }.
 * A missing default is the stored one; an override entry replaces the stored override of that account as a whole.
 */
export async function previewRetention(req: Request, env: Env, now = Date.now()): Promise<Response> {
  const body = await readJson(req);
  const def = body.default === undefined ? undefined : parseDefault(body.default);
  const overrides = parseOverrides(body.overrides);
  const [{ settings, meta }, growth] = await Promise.all([loadSettings(env, null), growthPerDay(env, now)]);
  const after = apply(settings, { kind: "retention", def, overrides });
  const order = await env.DB.prepare("SELECT id FROM accounts ORDER BY created_at, id LIMIT 500").all<{ id: string }>();
  const accounts = [];
  for (const { id } of order.results) {
    const m = meta.get(id);
    if (!m) continue;
    const plan = planOne(await loadData(env, id), after, id, m.frozen);
    const limit = limitFor(after, id).limit ?? BUILTIN_LIMIT_BYTES;
    const perDay = growth.get(id) ?? 0;
    accounts.push({
      account_id: id,
      name: m.name,
      used_bytes: plan.usedBytes,
      projected_bytes: plan.projectedBytes,
      head_bytes: Math.min(plan.headBytes, plan.usedBytes),
      freed_bytes: plan.usedBytes - plan.projectedBytes,
      limit_bytes: limit,
      rules: rulesFor(after, id, null).rules,
      snapshots_now: plan.snapshotsBefore,
      snapshots_after: plan.snapshotsAfter,
      removed_by_rules: plan.retentionRemove.length,
      removed_by_limit: plan.limitRemove.length,
      growth_bytes_per_day: Math.round(perDay),
      full_by: fullBy(plan.projectedBytes, limit, perDay, now),
    });
  }
  return json({
    generated_at: now,
    accounts,
    totals: {
      snapshots_removed: accounts.reduce((n, a) => n + a.snapshots_now - a.snapshots_after, 0),
      freed_bytes: accounts.reduce((n, a) => n + a.freed_bytes, 0),
    },
  });
}

/**
 * PUT /app/api/admin/retention: store the environment default and the overrides of the accounts named in the body.
 * A page that says v: 2 is asked for accept_deletions before anything is saved that deletes more; an older page cannot
 * ask, and gets only the one-day wait.
 */
export async function putRetention(req: Request, env: Env, actor: string): Promise<Response> {
  const body = await readJson(req);
  if (body.default === undefined) bad("invalid_default");
  const def = parseDefault(body.default);
  const overrides = parseOverrides(body.overrides);
  const saved = await saveChange(
    env,
    actor,
    (l) => {
      for (const id of overrides.keys()) {
        const m = l.meta.get(id);
        if (!m) throw new HttpError(404, "account_not_found");
        if (m.deleting) throw new HttpError(409, "account_deleting");
      }
      return { kind: "retention", def, overrides };
    },
    {
      ask: body.v === 2,
      accepted: body.accept_deletions === true,
      confirm: body.confirm,
      action: "retention.update",
      target: "global",
      name: "Default settings",
      detail: {
        default: { ...def.rules, limit_bytes: def.limit_bytes },
        overrides: Object.fromEntries([...overrides].map(([id, o]) => [id, { ...o.rules, limit_bytes: o.limit_bytes }])),
      },
    },
  );
  return json({ ok: true, ...saved });
}

/**
 * POST /app/api/admin/accounts/:id/cleanup: prune (rules, then limit) and collect blobs for one account now. While a
 * change waits, the rules from before it are used.
 */
export async function cleanupAccount(env: Env, actor: string, rawId: string, rawProfile: string | null = null): Promise<Response> {
  const id = parseUlid(rawId);
  const profile = rawProfile === null ? null : parseUlid(rawProfile);
  if (!(await env.DB.prepare("SELECT 1 AS x FROM accounts WHERE id = ?1").bind(id).first())) throw new HttpError(404, "account_not_found");
  if (profile !== null && !(await env.DB.prepare("SELECT 1 AS x FROM profiles WHERE id = ?1 AND account_id = ?2").bind(profile, id).first())) {
    throw new HttpError(404, "profile_not_found");
  }
  // an error object with its own words: the page shows them as they are (prunerules.ts)
  if (await rulesTooNew(env)) {
    console.log(JSON.stringify({ event: "cleanup_skipped", why: NEWER_RULES_MESSAGE }));
    return json({ error: { code: "newer_rules", message: NEWER_RULES_MESSAGE } }, 409);
  }
  const now = Date.now();
  // the true byte count, to plan against; the first write, so it is where the rights are looked at
  await asAdmin(env, { email: actor.replace(/^device:/, "") }, [recomputeAccountStmt(env, id)]);
  const before = (await env.DB.prepare("SELECT used_bytes AS n FROM accounts WHERE id = ?1").bind(id).first<{ n: number }>())!.n;
  const pruned = await pruneAccount(env, id, profile);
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
    // a change still waits: the rules from before it were used, and this many versions go only after it
    waiting_until: pruned.waiting_until,
    held_by_wait: pruned.held,
  };
  await auditStmt(env, actor, "retention.cleanup", id, profile === null ? out : { ...out, profile_id: profile }).run();
  return json({ ok: true, ...out });
}

/** GET .../accounts/:id/storage: where the account's stored bytes are, with the names to show them by. */
export async function getAccountStorage(env: Env, rawId: string): Promise<Response> {
  const id = parseUlid(rawId);
  const acc = await env.DB.prepare("SELECT name FROM accounts WHERE id = ?1").bind(id).first<{ name: string }>();
  if (!acc) throw new HttpError(404, "account_not_found");
  const [s, profiles] = await Promise.all([
    accountStorage(env, id),
    env.DB.prepare("SELECT id, name, deleted_at FROM profiles WHERE account_id = ?1 ORDER BY created_at LIMIT 1000").bind(id).all<{ id: string; name: string; deleted_at: number | null }>(),
  ]);
  const { versions, ...rest } = s;
  return json({
    account: { id, name: acc.name },
    ...rest,
    profiles: profiles.results.map((p) => {
      const mine = versions.filter((v) => v.profile_id === p.id);
      return { id: p.id, name: p.name, deleted: p.deleted_at !== null, versions: mine.length, removable: mine.filter((v) => v.remove).length };
    }),
    removable: versions.filter((v) => v.remove).length,
  });
}
