import {
  BUILTIN_LIMIT_BYTES,
  BUILTIN_RULES,
  MAX_LIMIT_BYTES,
  MAX_RULE,
  MIN_LIMIT_BYTES,
  RULE_KEYS,
  type RuleKey,
  type Rules,
} from "./retention";
import { limitFor, rulesFor, type RawRules, type Settings } from "./retentionSettings";
import { bad, parseUlid } from "./util";

/** Environment default: the rules plus the storage limit every account without an override gets. */
export interface Policy {
  rules: Rules;
  limit_bytes: number;
}
/** A per-account override: each rule is a number or null (inherit); limit_bytes null = inherit. */
export type RuleOverride = Record<RuleKey, number | null>;
export interface Override {
  rules: RuleOverride;
  limit_bytes: number | null;
}

export const NO_OVERRIDE: Readonly<Override> = Object.freeze({
  rules: Object.freeze(Object.fromEntries(RULE_KEYS.map((k) => [k, null]))) as RuleOverride,
  limit_bytes: null,
});

interface SettingsRow extends Rules {
  storage_limit_bytes: number | null;
}

/** The stored environment default, or the built-in one while nothing is stored. */
export async function loadDefaults(env: Env): Promise<Policy & { stored: boolean }> {
  const r = await env.DB.prepare(
    "SELECT keep_last, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly, storage_limit_bytes FROM retention_settings WHERE id = 1",
  ).first<SettingsRow>();
  if (!r) return { rules: { ...BUILTIN_RULES }, limit_bytes: BUILTIN_LIMIT_BYTES, stored: false };
  return {
    rules: Object.fromEntries(RULE_KEYS.map((k) => [k, r[k]])) as Rules,
    limit_bytes: r.storage_limit_bytes ?? BUILTIN_LIMIT_BYTES,
    stored: true,
  };
}

/** Every account's stored rule override, by account id. */
export async function loadRuleOverrides(env: Env): Promise<Map<string, RuleOverride>> {
  const { results } = await env.DB.prepare(
    "SELECT account_id, keep_last, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly FROM account_retention",
  ).all<{ account_id: string } & RuleOverride>();
  return new Map(results.map((r) => [r.account_id, Object.fromEntries(RULE_KEYS.map((k) => [k, r[k] ?? null])) as RuleOverride]));
}

// ---- the settings as prune.ts, the preview and the changes see them (retentionSettings.ts) ----

export interface AccountMeta {
  name: string;
  used_bytes: number;
  /** being deleted, or starting over with a new key: nothing of it is pruned meanwhile */
  frozen: boolean;
  /** being deleted: left out of lists, previews and changes */
  deleting: boolean;
}
export interface Loaded {
  settings: Settings;
  meta: Map<string, AccountMeta>;
}

/** The statements that read the settings of one account, or of all (null); `parseSettings` takes their results. */
export function settingsStmts(env: Env, accountId: string | null): D1PreparedStatement[] {
  const mine = (col: string) => (accountId === null ? "?1 IS NULL" : `${col} = ?1`);
  const q = (sql: string) => env.DB.prepare(sql).bind(accountId);
  return [
    env.DB.prepare(`SELECT ${RULE_KEYS.join(", ")}, storage_limit_bytes FROM retention_settings WHERE id = 1`),
    env.DB.prepare(`SELECT id, name, ${RULE_KEYS.join(", ")}, storage_limit_bytes, updated_at FROM backup_groups`),
    q(`SELECT id, name, used_bytes, quota_bytes, backup_group_id, prune_hold_until, deleting_at IS NOT NULL AS deleting,
              (deleting_at IS NOT NULL OR EXISTS (SELECT 1 FROM key_resets k WHERE k.account_id = accounts.id)) AS frozen
         FROM accounts WHERE ${mine("id")}`),
    q(`SELECT account_id, ${RULE_KEYS.join(", ")} FROM account_retention WHERE ${mine("account_id")}`),
    q(`SELECT g.profile_id AS profile_id, g.group_id AS group_id, p.account_id AS account_id
         FROM backup_group_profiles g JOIN profiles p ON p.id = g.profile_id WHERE ${mine("p.account_id")}`),
  ];
}
/** How many statements settingsStmts returns. */
export const SETTINGS_STMTS = 5;

const rawRules = (r: Record<string, unknown>): RawRules => Object.fromEntries(RULE_KEYS.map((k) => [k, r[k] ?? null])) as RawRules;

export function parseSettings(results: D1Result[]): Loaded {
  const [d, g, a, o, p] = results.map((r) => r.results as Record<string, unknown>[]);
  const def = d![0];
  const own = new Map(o!.map((r) => [r.account_id as string, rawRules(r)]));
  return {
    settings: {
      def: def ? { rules: rawRules(def), limit: def.storage_limit_bytes ?? null } : null,
      groups: new Map(
        g!.map((r) => [r.id as string, { name: r.name as string, rules: rawRules(r), limit: r.storage_limit_bytes ?? null, updated_at: r.updated_at as number }]),
      ),
      accounts: new Map(
        a!.map((r) => [
          r.id as string,
          {
            group: (r.backup_group_id as string | null) ?? null,
            quota: r.quota_bytes ?? null,
            own: own.get(r.id as string) ?? null,
            hold_until: (r.prune_hold_until as number | null) ?? null,
          },
        ]),
      ),
      profiles: new Map(p!.map((r) => [r.profile_id as string, { group: r.group_id as string, account: (r.account_id as string | null) ?? "" }])),
    },
    meta: new Map(a!.map((r) => [r.id as string, { name: r.name as string, used_bytes: r.used_bytes as number, frozen: !!r.frozen, deleting: !!r.deleting }])),
  };
}

export async function loadSettings(env: Env, accountId: string | null): Promise<Loaded> {
  return parseSettings(await env.DB.batch(settingsStmts(env, accountId)));
}

/**
 * The policy one account is subject to now (for the device-facing usage answer): what its profiles without a group of
 * their own get.
 */
export async function effectiveFor(env: Env, accountId: string): Promise<Policy & { rules_overridden: boolean; limit_overridden: boolean }> {
  const { settings } = await loadSettings(env, accountId);
  const r = rulesFor(settings, accountId, null);
  const a = settings.accounts.get(accountId);
  return {
    rules: r.rules,
    limit_bytes: limitFor(settings, accountId).limit ?? BUILTIN_LIMIT_BYTES,
    rules_overridden: RULE_KEYS.some((k) => r.rule_sources[k] === "own"),
    limit_overridden: a?.quota != null,
  };
}

/** The limit an account gets when it has no value of its own (its group's, the default's, the built-in one). */
export async function inheritedLimit(env: Env, accountId: string): Promise<number> {
  const { settings } = await loadSettings(env, accountId);
  const a = settings.accounts.get(accountId);
  if (a) a.quota = null;
  return limitFor(settings, accountId).limit ?? BUILTIN_LIMIT_BYTES;
}

// ---- validation (input from the administrator) ----

function rule(v: unknown, code: string, nullable: boolean): number | null {
  if (v === null || v === undefined) {
    if (nullable) return null;
    bad(code);
  }
  if (typeof v !== "number" || !Number.isInteger(v) || v < 0 || v > MAX_RULE) bad(code);
  return v;
}

export function parseLimit(v: unknown, nullable: boolean): number | null {
  if (v === null || v === undefined) {
    if (nullable) return null;
    bad("invalid_limit_bytes");
  }
  if (typeof v !== "number" || !Number.isSafeInteger(v) || v < MIN_LIMIT_BYTES || v > MAX_LIMIT_BYTES) bad("invalid_limit_bytes");
  return v;
}

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);

/** {keep_last, ..., limit_bytes}: all required (the environment default). */
export function parseDefault(v: unknown): Policy {
  if (!isObj(v)) bad("invalid_default");
  const rules = Object.fromEntries(RULE_KEYS.map((k) => [k, rule(v[k], `invalid_${k}`, false)])) as Rules;
  return { rules, limit_bytes: parseLimit(v.limit_bytes, false)! };
}

/** {keep_last?: n|null, ..., limit_bytes?: n|null}: a missing field or null means inherit. */
export function parseOverride(v: unknown): Override {
  if (!isObj(v)) bad("invalid_override");
  const rules = Object.fromEntries(RULE_KEYS.map((k) => [k, rule(v[k], `invalid_${k}`, true)])) as RuleOverride;
  return { rules, limit_bytes: parseLimit(v.limit_bytes, true) };
}

export function parseOverrides(v: unknown): Map<string, Override> {
  const out = new Map<string, Override>();
  if (v === undefined || v === null) return out;
  if (!isObj(v)) bad("invalid_overrides");
  const keys = Object.keys(v);
  if (keys.length > 500) bad("too_many_overrides");
  for (const id of keys) {
    out.set(parseUlid(id), parseOverride(v[id]));
  }
  return out;
}
