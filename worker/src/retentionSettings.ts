// What is kept for which profile (DESIGN section 97). Pure code: the settings as they are stored, what they mean for
// one account and profile, what a change does to them, and whether it deletes more. prune.ts plans with it, and the
// preview and the save of a change use the same functions, so the three cannot drift apart.
//
// The most specific wins: the profile's group, the account's own values, the account's group, the server default, the
// built-in values. A setting that makes no sense means "keep everything", never "use something else".
import { BUILTIN_LIMIT_BYTES, BUILTIN_RULES, MAX_RULE, RULE_KEYS, anyRuleOn, type RuleKey, type Rules } from "./retention";

/** A stored rule set: the values are whatever the database holds, checked by whoever uses them. */
export type RawRules = Record<RuleKey, unknown>;

export interface DefaultRow {
  rules: RawRules;
  limit: unknown;
}
export interface GroupRow {
  name: string;
  rules: RawRules;
  limit: unknown;
  updated_at: number;
}
export interface AccountSettings {
  /** accounts.backup_group_id */
  group: string | null;
  /** accounts.quota_bytes */
  quota: unknown;
  /** account_retention: null fields inherit */
  own: RawRules | null;
  hold_until: number | null;
}
export interface ProfileGroup {
  group: string;
  account: string;
}
export interface Settings {
  /** null = no default was ever saved */
  def: DefaultRow | null;
  groups: Map<string, GroupRow>;
  accounts: Map<string, AccountSettings>;
  /** only the profiles that have a group of their own */
  profiles: Map<string, ProfileGroup>;
}

export type Source = "profile_group" | "own" | "group" | "default" | "builtin";

export const ALL_OFF: Readonly<Rules> = Object.freeze(Object.fromEntries(RULE_KEYS.map((k) => [k, 0])) as Rules);

const ruleOk = (v: unknown): v is number => typeof v === "number" && Number.isInteger(v) && v >= 0 && v <= MAX_RULE;
const limitOk = (v: unknown): v is number => typeof v === "number" && Number.isSafeInteger(v) && v >= 0;
const isNull = (v: unknown) => v === null || v === undefined;
const fullOk = (r: RawRules) => RULE_KEYS.every((k) => ruleOk(r[k]));

/**
 * True when something this account's pruning depends on cannot be understood (a damaged value, or a group that is not
 * there). Nothing of the account is pruned then.
 */
export function unreadable(s: Settings, accountId: string): boolean {
  const badGroup = (id: string) => {
    const g = s.groups.get(id);
    return !g || !fullOk(g.rules) || !(isNull(g.limit) || limitOk(g.limit));
  };
  if (s.def && (!fullOk(s.def.rules) || !(isNull(s.def.limit) || limitOk(s.def.limit)))) return true;
  const a = s.accounts.get(accountId);
  if (a) {
    if (!(isNull(a.quota) || limitOk(a.quota))) return true;
    if (a.own && !RULE_KEYS.every((k) => isNull(a.own![k]) || ruleOk(a.own![k]))) return true;
    if (a.group !== null && badGroup(a.group)) return true;
  }
  for (const p of s.profiles.values()) if (p.account === accountId && badGroup(p.group)) return true;
  return false;
}

export interface Resolved {
  rules: Rules;
  /** where each rule comes from */
  rule_sources: Record<RuleKey, Source>;
  /** where the rules as a whole come from: the most specific level that gives any of them */
  source: Source;
  /** the group behind "profile_group" or "group" */
  group_id: string | null;
}

/** The rules of one profile of an account; profileId null: what a profile without a group of its own gets. */
export function rulesFor(s: Settings, accountId: string, profileId: string | null): Resolved {
  const a = s.accounts.get(accountId);
  const pg = profileId === null ? undefined : s.profiles.get(profileId);
  const pgRow = pg && s.groups.get(pg.group);
  const agRow = a?.group != null ? s.groups.get(a.group) : undefined;
  const rules = {} as Rules;
  const sources = {} as Record<RuleKey, Source>;
  for (const k of RULE_KEYS) {
    let v: unknown;
    let from: Source;
    if (pgRow) [v, from] = [pgRow.rules[k], "profile_group"];
    else if (!isNull(a?.own?.[k])) [v, from] = [a!.own![k], "own"];
    else if (agRow) [v, from] = [agRow.rules[k], "group"];
    else if (s.def) [v, from] = [s.def.rules[k], "default"];
    else [v, from] = [BUILTIN_RULES[k], "builtin"];
    rules[k] = ruleOk(v) ? v : 0;
    sources[k] = from;
  }
  const order: Source[] = ["profile_group", "own", "group", "default", "builtin"];
  const source = order.find((o) => RULE_KEYS.some((k) => sources[k] === o))!;
  return { rules, rule_sources: sources, source, group_id: source === "profile_group" ? pg!.group : (a?.group ?? null) };
}

/** The storage limit of an account: its own, its group's, the default's, the built-in one. null = cannot be read. */
export function limitFor(s: Settings, accountId: string): { limit: number | null; source: Source } {
  const a = s.accounts.get(accountId);
  const g = a?.group != null ? s.groups.get(a.group) : undefined;
  const pick = (v: unknown, source: Source) => ({ limit: limitOk(v) ? v : null, source });
  if (!isNull(a?.quota)) return pick(a!.quota, "own");
  if (g && !isNull(g.limit)) return pick(g.limit, "group");
  if (s.def && !isNull(s.def.limit)) return pick(s.def.limit, "default");
  return { limit: BUILTIN_LIMIT_BYTES, source: "builtin" };
}

// ---- deleting more ----

/** Whether some rule keeps less under `b` than under `a` ("every rule off" keeps everything, so it is the most). */
export function rulesShrink(a: Rules, b: Rules): boolean {
  if (!anyRuleOn(b)) return false;
  if (!anyRuleOn(a)) return true;
  return RULE_KEYS.some((k) => b[k] < a[k]);
}

export interface Comparison {
  /** accounts for which some profile's rules or the limit differ */
  affected: string[];
  /** some rule or limit got smaller for one of them */
  shrinks: boolean;
  /** the default rules differ: they are also the rules of versions that belong to no account */
  orphans: boolean;
}

export function compare(before: Settings, after: Settings): Comparison {
  const out: Comparison = { affected: [], shrinks: false, orphans: false };
  const mapped = new Map<string, Set<string>>();
  for (const s of [before, after]) {
    for (const [pid, p] of s.profiles) {
      let set = mapped.get(p.account);
      if (!set) mapped.set(p.account, (set = new Set()));
      set.add(pid);
    }
  }
  const eff = (s: Settings, acc: string, pid: string | null) => (unreadable(s, acc) ? ALL_OFF : rulesFor(s, acc, pid).rules);
  const lim = (s: Settings, acc: string) => (unreadable(s, acc) ? Infinity : (limitFor(s, acc).limit ?? Infinity));
  for (const acc of new Set([...before.accounts.keys(), ...after.accounts.keys()])) {
    let differs = false;
    const l0 = lim(before, acc);
    const l1 = lim(after, acc);
    if (l0 !== l1) differs = true;
    if (l1 < l0) out.shrinks = true;
    for (const pid of [null, ...(mapped.get(acc) ?? [])]) {
      const a = eff(before, acc, pid);
      const b = eff(after, acc, pid);
      if (RULE_KEYS.some((k) => a[k] !== b[k])) differs = true;
      if (rulesShrink(a, b)) out.shrinks = true;
    }
    if (differs) out.affected.push(acc);
  }
  // no account has the id "": this is the default, for versions of no account
  const d0 = eff(before, "", null);
  const d1 = eff(after, "", null);
  out.orphans = RULE_KEYS.some((k) => d0[k] !== d1[k]);
  if (rulesShrink(d0, d1)) out.shrinks = true;
  return out;
}

// ---- changes ----

export type FullGroup = { name: string; rules: Rules; limit: number | null };
export type Change =
  | { kind: "retention"; def?: { rules: Rules; limit_bytes: number }; overrides: Map<string, { rules: Record<RuleKey, number | null>; limit_bytes: number | null }> }
  | ({ kind: "group"; id: string; updated_at: number } & FullGroup)
  | { kind: "delete_group"; id: string; accounts: "keep_values" | "default"; profiles: string /* "account" or a group id */ }
  | {
      kind: "members";
      id: string;
      add_accounts: string[];
      add_profiles: { id: string; account: string }[];
      remove_accounts: string[];
      remove_profiles: string[];
      clear_own: boolean;
    };

const copy = (s: Settings): Settings => ({
  def: s.def,
  groups: new Map(s.groups),
  accounts: new Map([...s.accounts].map(([k, v]) => [k, { ...v }])),
  profiles: new Map(s.profiles),
});

/** The settings as they are once `c` is saved. `s` is not changed. The caller has checked that the ids exist. */
export function apply(s: Settings, c: Change): Settings {
  const out = copy(s);
  switch (c.kind) {
    case "retention": {
      if (c.def) out.def = { rules: { ...c.def.rules }, limit: c.def.limit_bytes };
      for (const [id, o] of c.overrides) {
        const a = out.accounts.get(id);
        if (!a) continue;
        a.own = RULE_KEYS.some((k) => o.rules[k] !== null) ? { ...o.rules } : null;
        a.quota = o.limit_bytes;
      }
      break;
    }
    case "group":
      out.groups.set(c.id, { name: c.name, rules: { ...c.rules }, limit: c.limit, updated_at: c.updated_at });
      break;
    case "delete_group": {
      const g = out.groups.get(c.id);
      out.groups.delete(c.id);
      for (const a of out.accounts.values()) {
        if (a.group !== c.id) continue;
        a.group = null;
        if (c.accounts === "keep_values" && g) {
          a.own = Object.fromEntries(RULE_KEYS.map((k) => [k, isNull(a.own?.[k]) ? g.rules[k] : a.own![k]])) as RawRules;
          if (isNull(a.quota) && !isNull(g.limit)) a.quota = g.limit;
        }
      }
      for (const [pid, p] of s.profiles) {
        if (p.group !== c.id) continue;
        if (c.profiles === "account") out.profiles.delete(pid);
        else out.profiles.set(pid, { group: c.profiles, account: p.account });
      }
      break;
    }
    case "members": {
      for (const id of c.add_accounts) {
        const a = out.accounts.get(id);
        if (!a) continue;
        a.group = c.id;
        if (c.clear_own) a.own = null;
      }
      for (const id of c.remove_accounts) {
        const a = out.accounts.get(id);
        if (a?.group === c.id) a.group = null;
      }
      for (const p of c.add_profiles) out.profiles.set(p.id, { group: c.id, account: p.account });
      for (const id of c.remove_profiles) if (out.profiles.get(id)?.group === c.id) out.profiles.delete(id);
      break;
    }
  }
  return out;
}

// ---- what a change wrote, so that it can be taken back ----

/** One stored thing before and after a change; null = not there. */
export type Entry =
  | { k: "default"; before: DefaultRow | null; after: DefaultRow | null }
  | { k: "group"; id: string; before: GroupRow | null; after: GroupRow | null }
  | { k: "account_group"; id: string; before: string | null; after: string | null }
  | { k: "account_quota"; id: string; before: unknown; after: unknown }
  | { k: "account_own"; id: string; before: RawRules | null; after: RawRules | null }
  | { k: "profile"; id: string; before: string | null; after: string | null };

const sameRules = (a: RawRules | null, b: RawRules | null) => (!a || !b ? a === b : RULE_KEYS.every((k) => (a[k] ?? null) === (b[k] ?? null)));
const sameDefault = (a: DefaultRow | null, b: DefaultRow | null) =>
  !a || !b ? a === b : sameRules(a.rules, b.rules) && (a.limit ?? null) === (b.limit ?? null);
const sameGroup = (a: GroupRow | null, b: GroupRow | null) =>
  !a || !b ? a === b : a.name === b.name && sameRules(a.rules, b.rules) && (a.limit ?? null) === (b.limit ?? null);

export function diff(before: Settings, after: Settings): Entry[] {
  const out: Entry[] = [];
  if (!sameDefault(before.def, after.def)) out.push({ k: "default", before: before.def, after: after.def });
  for (const id of new Set([...before.groups.keys(), ...after.groups.keys()])) {
    const a = before.groups.get(id) ?? null;
    const b = after.groups.get(id) ?? null;
    if (!sameGroup(a, b)) out.push({ k: "group", id, before: a, after: b });
  }
  for (const [id, a] of before.accounts) {
    const b = after.accounts.get(id);
    if (!b) continue;
    if (a.group !== b.group) out.push({ k: "account_group", id, before: a.group, after: b.group });
    if ((a.quota ?? null) !== (b.quota ?? null)) out.push({ k: "account_quota", id, before: a.quota ?? null, after: b.quota ?? null });
    if (!sameRules(a.own, b.own)) out.push({ k: "account_own", id, before: a.own, after: b.own });
  }
  for (const id of new Set([...before.profiles.keys(), ...after.profiles.keys()])) {
    const a = before.profiles.get(id)?.group ?? null;
    const b = after.profiles.get(id)?.group ?? null;
    if (a !== b) out.push({ k: "profile", id, before: a, after: b });
  }
  return out;
}

/**
 * Take a change back: the settings with every entry at its old value. null when something was changed again since,
 * and taking it back would undo that too. Accounts that are gone are left alone.
 */
export function revert(s: Settings, entries: Entry[], profileAccounts: Map<string, string>): Settings | null {
  const out = copy(s);
  for (const e of entries) {
    switch (e.k) {
      case "default":
        if (!sameDefault(s.def, e.after)) return null;
        out.def = e.before;
        break;
      case "group":
        if (!sameGroup(s.groups.get(e.id) ?? null, e.after)) return null;
        if (e.before) out.groups.set(e.id, e.before);
        else out.groups.delete(e.id);
        break;
      case "profile": {
        const account = profileAccounts.get(e.id);
        if (account === undefined) break; // removed meanwhile
        if ((s.profiles.get(e.id)?.group ?? null) !== e.after) return null;
        if (e.before === null) out.profiles.delete(e.id);
        else out.profiles.set(e.id, { group: e.before, account });
        break;
      }
      default: {
        const a = out.accounts.get(e.id);
        if (!a) break;
        if (e.k === "account_group") {
          if (a.group !== e.after) return null;
          a.group = e.before;
        } else if (e.k === "account_quota") {
          if ((a.quota ?? null) !== (e.after ?? null)) return null;
          a.quota = e.before;
        } else {
          if (!sameRules(a.own, e.after)) return null;
          a.own = e.before;
        }
      }
    }
  }
  return out;
}
