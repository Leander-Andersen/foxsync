// The changes that still wait (DESIGN section 97). For a day after a change that deletes more, the rules from before it
// go on: a version is deleted only when the settings of today AND every rule set still waiting delete it. The old rules
// are stored with the change, resolved, so that nothing is worked out again from settings that have moved on.
import { MAX_RULE, RULE_KEYS, type Rules } from "./retention";
import { limitFor, rulesFor, unreadable, type Settings } from "./retentionSettings";

/**
 * The version of the rules this Worker understands, kept in server_settings under `prune_rules` once groups or waiting
 * changes exist. A Worker that finds a higher number, or anything it cannot read, cleans up nothing.
 */
export const RULES_VERSION = 2;

export const newerRules = (value: string | null | undefined): boolean =>
  value !== null && value !== undefined && !(/^\d{1,4}$/.test(value) && Number(value) <= RULES_VERSION);

export const NEWER_RULES_MESSAGE = "A newer foxsync set the backup rules; nothing is cleaned up until this server is updated";

/** The rules (in RULE_KEYS order) and, for an account, the storage limit (null: the limit deletes nothing). */
type Packed = number[];
export interface StoredOld {
  /** by account id; "*" = accounts made after the change; "-" = versions of no account. null = could not be read */
  a: Record<string, { l: number | null; r: Packed } | null>;
  /** by profile id, for every profile of those accounts. null = could not be read */
  p: Record<string, Packed | null>;
  /** only for a cancellation: taking the change back deletes more than the settings of before (listChanges says so) */
  d?: boolean;
}

const pack = (r: Rules): Packed => RULE_KEYS.map((k) => r[k]);

export function oldAccount(s: Settings, accountId: string): { l: number | null; r: Packed } | null {
  if (unreadable(s, accountId)) return null;
  return { l: accountId === "" ? null : limitFor(s, accountId).limit, r: pack(rulesFor(s, accountId, null).rules) };
}

export function oldProfile(s: Settings, accountId: string, profileId: string): Packed | null {
  return unreadable(s, accountId) ? null : pack(rulesFor(s, accountId, profileId).rules);
}

/**
 * The rules of `before` for the accounts a change touches, to be stored with it. When the default changes, versions of
 * no account and accounts made during the wait are bound by the old default too.
 */
export async function oldRules(env: Env, before: Settings, after: Settings, affected: string[], orphans: boolean): Promise<StoredOld> {
  const out: StoredOld = { a: {}, p: {} };
  for (const id of affected) out.a[id] = oldAccount(before, id);
  if (orphans) out.a["-"] = oldAccount(before, "");
  // no account has the id "*": the default as it was
  if (orphans || limitFor(before, "*").limit !== limitFor(after, "*").limit) out.a["*"] = oldAccount(before, "*");
  const { results } = await env.DB.prepare("SELECT id, account_id FROM profiles WHERE account_id IN (SELECT value FROM json_each(?1))")
    .bind(JSON.stringify(affected))
    .all<{ id: string; account_id: string }>();
  for (const r of results) out.p[r.id] = oldProfile(before, r.account_id, r.id);
  return out;
}

/** What one waiting change says about one account. */
export type Wait =
  | { bad: true }
  | {
      bad: false;
      /** undefined: the change says nothing about the account as a whole; null: it could not be read */
      account: { limit: number | null; rules: Rules } | null | undefined;
      /** the account's profiles the change knows; null: keep everything of it */
      profiles: Map<string, Rules | null>;
      until: number;
    };

/**
 * The waiting changes as far as they concern one account ("" = versions of no account). SQLite picks the parts out, so
 * a long list of changes is not parsed for every account.
 */
export function waitStmt(env: Env, accountId: string, now: number): D1PreparedStatement {
  const key = accountId === "" ? "-" : accountId;
  const ok = "json_valid(old) AND json_type(old, '$.a') = 'object' AND json_type(old, '$.p') = 'object'";
  return env.DB.prepare(
    `SELECT until, CASE WHEN ${ok} THEN 0 ELSE 1 END AS bad,
            CASE WHEN ${ok} THEN
              CASE WHEN json_type(old, '$.a."' || ?1 || '"') IS NOT NULL THEN json_object('v', json_extract(old, '$.a."' || ?1 || '"'))
                   WHEN ?1 != '-' AND ?1 >= substr(id, 1, 10) AND json_type(old, '$.a."*"') IS NOT NULL THEN json_object('v', json_extract(old, '$.a."*"'))
              END
            END AS account,
            CASE WHEN ${ok} THEN
              (SELECT json_group_object(j.key, json(j.value)) FROM json_each(old, '$.p') j
                WHERE j.key IN (SELECT id FROM profiles WHERE account_id IS ?3))
            END AS profiles
       FROM backup_changes WHERE until > ?2`,
  ).bind(key, now, accountId === "" ? null : accountId);
}

const ruleOk = (v: unknown) => typeof v === "number" && Number.isInteger(v) && v >= 0 && v <= MAX_RULE;
const isObj = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);

function unpack(v: unknown): Rules {
  if (!Array.isArray(v) || v.length !== RULE_KEYS.length || !v.every(ruleOk)) throw new Error("bad rules");
  return Object.fromEntries(RULE_KEYS.map((k, i) => [k, v[i] as number])) as Rules;
}

export function parseWaits(rows: Record<string, unknown>[]): Wait[] {
  return rows.map((row): Wait => {
    try {
      if (row.bad) return { bad: true };
      let account: { limit: number | null; rules: Rules } | null | undefined;
      if (row.account !== null) {
        const { v } = JSON.parse(row.account as string) as { v: unknown };
        if (v === null) account = null;
        else {
          if (!isObj(v) || !(v.l === null || (typeof v.l === "number" && v.l >= 0))) return { bad: true };
          account = { limit: v.l as number | null, rules: unpack(v.r) };
        }
      }
      const profiles = new Map<string, Rules | null>();
      for (const [id, r] of Object.entries(JSON.parse(row.profiles as string) as Record<string, unknown>)) {
        profiles.set(id, r === null ? null : unpack(r));
      }
      return { bad: false, account, profiles, until: row.until as number };
    } catch {
      return { bad: true };
    }
  });
}
