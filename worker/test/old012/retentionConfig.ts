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
import { bad, parseUlid } from "../../src/util";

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

/** Merge an override over the defaults. `quota` is accounts.quota_bytes. */
export function effective(def: Policy, rules: Partial<Record<RuleKey, number | null>> | null | undefined, quota: number | null | undefined): Policy {
  const out = { ...def.rules };
  for (const k of RULE_KEYS) {
    const v = rules?.[k];
    if (typeof v === "number") out[k] = v;
  }
  return { rules: out, limit_bytes: quota ?? def.limit_bytes };
}

/** Every account's stored rule override, by account id. */
export async function loadRuleOverrides(env: Env): Promise<Map<string, RuleOverride>> {
  const { results } = await env.DB.prepare(
    "SELECT account_id, keep_last, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly FROM account_retention",
  ).all<{ account_id: string } & RuleOverride>();
  return new Map(results.map((r) => [r.account_id, Object.fromEntries(RULE_KEYS.map((k) => [k, r[k] ?? null])) as RuleOverride]));
}

/** The policy one account is subject to now (for the device-facing usage answer). */
export async function effectiveFor(env: Env, accountId: string): Promise<Policy & { rules_overridden: boolean; limit_overridden: boolean }> {
  const [def, ov, acc] = await Promise.all([
    loadDefaults(env),
    env.DB.prepare("SELECT keep_last, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly FROM account_retention WHERE account_id = ?1")
      .bind(accountId)
      .first<RuleOverride>(),
    env.DB.prepare("SELECT quota_bytes FROM accounts WHERE id = ?1").bind(accountId).first<{ quota_bytes: number | null }>(),
  ]);
  const p = effective(def, ov, acc?.quota_bytes);
  return {
    ...p,
    rules_overridden: !!ov && RULE_KEYS.some((k) => ov[k] !== null && ov[k] !== undefined),
    limit_overridden: acc?.quota_bytes != null,
  };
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
