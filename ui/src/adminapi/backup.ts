import { A, enc, type Call } from "./http";

// ---- backup retention (admin, DESIGN section 34) ----
export const RULE_KEYS = ["keep_last", "keep_hourly", "keep_daily", "keep_weekly", "keep_monthly", "keep_yearly"] as const;
export type RuleKey = (typeof RULE_KEYS)[number];
export type Rules = Record<RuleKey, number>;
export type RuleOverride = Record<RuleKey, number | null>;
export interface RetentionPolicy {
  rules: Rules;
  limit_bytes: number;
}
export interface RetentionOverride {
  rules: RuleOverride;
  limit_bytes: number | null;
}
export interface RetentionConfig {
  default: RetentionPolicy;
  /** false while nothing is stored: the built-in defaults are shown */
  stored: boolean;
  builtin: RetentionPolicy;
  bounds: { max_rule: number; min_limit_bytes: number; max_limit_bytes: number };
  accounts: { id: string; name: string; used_bytes: number; override: RetentionOverride }[];
}
/** what the form sends to the preview and save routes; a missing field of an override means inherit */
export interface RetentionDraft {
  default: { [K in RuleKey]: number } & { limit_bytes: number };
  overrides: Record<string, Partial<Record<RuleKey, number | null>> & { limit_bytes?: number | null }>;
}
export interface CleanupResult {
  /** a change still waits: the rules from before it were used, and `held_by_wait` versions go only after it */
  waiting_until: number | null;
  held_by_wait: number;
  snapshots_removed: number;
  removed_by_rules: number;
  removed_by_limit: number;
  blobs_deleted: number;
  bytes_before: number;
  bytes_after: number;
}

// ---- backup groups (DESIGN section 97) ----
export type Source = "profile_group" | "own" | "group" | "default" | "builtin";
export interface Group {
  id: string;
  name: string;
  rules: Rules;
  limit_bytes: number | null;
  /** the updated_at this page loaded: a save by another admin in between is refused */
  version: number;
  accounts: number;
  profiles: number;
}
export interface GroupDraft {
  name: string;
  rules: Rules;
  limit_bytes: number | null;
}
export interface Person {
  id: string;
  name: string;
  emails: string[];
}
export interface ProfileRow {
  id: string;
  name: string;
  family: string;
  account: Person;
  versions: number;
  last_commit_at: number | null;
  source: Source;
  group: { id: string; name: string } | null;
  unreadable: boolean;
  bytes: number;
}
export interface ProfileDetail extends ProfileRow {
  rules: Rules;
  limit_bytes: number | null;
  limit_source: Source;
  oldest_at: number | null;
  account_used_bytes: number;
  prune_hold_until: number | null;
}
export interface GroupAccount extends Person {
  own_values: boolean;
  group_id?: string | null;
}
export interface GroupProfile {
  id: string;
  name: string;
  account: { id: string; name: string };
}
export type BackupChange =
  | { kind: "default"; default?: RetentionDraft["default"]; overrides?: RetentionDraft["overrides"] }
  | ({ kind: "group"; id: string } & GroupDraft)
  | { kind: "delete_group"; id: string; accounts: "keep_values" | "default"; profiles: string }
  | ({ kind: "members"; id: string } & MemberChange);
export interface MemberChange {
  add_accounts?: string[];
  add_profiles?: string[];
  remove_accounts?: string[];
  remove_profiles?: string[];
  clear_own?: boolean;
}
export interface ChangeCount {
  id: string;
  name: string;
  new_versions: number;
  new_profiles: number;
  new_bytes: number;
  /** the profiles that lose versions, the most first (an older server does not name them) */
  profiles?: { id: string; name: string; new_versions: number; new_bytes: number }[];
}
/** Sent with a save: the yes to deleting, with whatever the preview said it was counted from (given back as it came). */
export type Confirm = { accept_deletions: boolean; confirm?: unknown };
export interface Preview {
  affected: string[];
  tightens: boolean;
  check_limit?: number;
  /** how many versions more go; null: too many accounts to count */
  versions: number | null;
  confirm: string;
  /** versions of no account, which follow the default */
  orphans?: { versions: number; new_versions: number; bytes: number; new_profiles?: number; new_bytes?: number };
}
export interface PendingChange {
  id: string;
  at: number;
  actor: string;
  action: string;
  name: string;
  accounts: number;
  until: number;
  /** false for a merge and for a cancellation */
  can_cancel: boolean;
  /** it takes an earlier change back; `deletes`: going back deletes old versions itself */
  cancellation?: boolean;
  deletes?: boolean;
  /** the groups it touched, the account whose own storage limit it changed, and how many it put in or took out */
  groups?: string[];
  account_id?: string | null;
  added_accounts?: number;
  removed_accounts?: number;
  added_profiles?: number;
  removed_profiles?: number;
}
export interface Saved {
  affected: number;
  hold_until: number | null;
}
export interface ListQuery {
  q?: string;
  limit?: number;
  cursor?: string | null;
  group?: string;
  sort?: string;
}
export interface Rows<R> {
  rows: R[];
  next_cursor: string | null;
  total: number;
}

/** Where an account's stored bytes are; freeable is what "Clean up now" would delete. */
export interface AccountStorage {
  account: { id: string; name: string };
  used_bytes: number;
  limit_bytes: number | null;
  parts: { profile_id: string; layer: string; now: number; older: number; freeable: number }[];
  profiles: { id: string; name: string; deleted: boolean; versions: number; removable: number }[];
  removable: number;
  waiting_until: number | null;
  newer_rules: boolean;
}
export interface GroupStorage {
  accounts: { id: string; name: string; bytes: number }[];
  /** profiles put in the group by themselves */
  profiles: { id: string; name: string; account_id: string; account_name: string; bytes: number }[];
}

export interface BackupApi {
  accountStorage(id: string): Promise<AccountStorage>;
  groupStorage(id: string): Promise<GroupStorage>;
  /** storage limit override in bytes; null = back to the default */
  setQuota(id: string, bytes: number | null, confirm: Confirm): Promise<{ hold_until: number | null }>;
  retention(): Promise<RetentionConfig>;
  saveRetention(draft: RetentionDraft, confirm: Confirm): Promise<Saved>;
  /** prune (rules, then the storage limit) and collect blobs for one account now, using the stored policy */
  cleanup(id: string, profile?: string | null): Promise<CleanupResult>;

  backupProfiles(q: ListQuery): Promise<Rows<ProfileRow>>;
  backupProfile(id: string): Promise<ProfileDetail>;
  backupAccounts(q: ListQuery): Promise<Rows<GroupAccount>>;
  groups(q: ListQuery): Promise<Rows<Group>>;
  group(id: string): Promise<Group>;
  createGroup(draft: GroupDraft): Promise<Group>;
  updateGroup(id: string, draft: GroupDraft, version: number, confirm: Confirm): Promise<Saved>;
  deleteGroup(id: string, how: { accounts: "keep_values" | "default"; profiles: string }, confirm: Confirm): Promise<Saved>;
  groupAccounts(id: string, q: ListQuery): Promise<Rows<GroupAccount>>;
  groupProfiles(id: string, q: ListQuery): Promise<Rows<GroupProfile>>;
  changeMembers(id: string, change: MemberChange, confirm: Confirm): Promise<Saved>;
  /** read only: which accounts a change touches, and whether it lowers a number */
  previewChange(change: BackupChange): Promise<Preview>;
  /** read only: what would newly be deleted, for at most five accounts */
  countChange(change: BackupChange, accounts: string[]): Promise<ChangeCount[]>;
  pendingChanges(): Promise<PendingChange[]>;
  /** refused with would_delete when taking it back deletes more: confirm and ask again */
  cancelChange(id: string, confirm: Confirm): Promise<void>;
}

const query = (q: ListQuery, extra?: Record<string, string>) => {
  const u = new URLSearchParams(extra);
  u.set("limit", String(q.limit ?? 50));
  for (const k of ["q", "cursor", "group", "sort"] as const) if (q[k]) u.set(k, q[k]!);
  return "?" + u.toString();
};

export function backupApi({ get, http }: Call): BackupApi {
  const B = A + "backup/";
  const list = async <R,>(url: string, key: string): Promise<Rows<R>> => {
    const r = await get<Record<string, unknown>>(url);
    return { rows: r[key] as R[], next_cursor: r.next_cursor as string | null, total: r.total as number };
  };
  return {
    setQuota: (id, bytes, confirm) => http("PUT", A + `accounts/${enc(id)}/quota`, { quota_bytes: bytes, v: 2, ...confirm }),
    retention: () => get<RetentionConfig>(A + "retention"),
    saveRetention: (draft, confirm) => http<Saved>("PUT", A + "retention", { ...draft, v: 2, ...confirm }),
    cleanup: (id, profile) => http<CleanupResult>("POST", A + `accounts/${enc(id)}/cleanup`, profile ? { profile_id: profile } : {}),
    accountStorage: (id) => get(A + `accounts/${enc(id)}/storage`),
    groupStorage: (id) => get(B + `groups/${enc(id)}/storage`),

    backupProfiles: (q) => list(B + "profiles" + query(q), "profiles"),
    backupProfile: (id) => get(B + "profiles/" + enc(id)),
    backupAccounts: (q) => list(B + "accounts" + query(q), "accounts"),
    groups: (q) => list(B + "groups" + query(q), "groups"),
    group: (id) => get(B + "groups/" + enc(id)),
    createGroup: (draft) => http("POST", B + "groups", draft),
    updateGroup: (id, draft, version, confirm) => http("PUT", B + "groups/" + enc(id), { ...draft, version, ...confirm }),
    deleteGroup: (id, how, confirm) => http("DELETE", B + "groups/" + enc(id), { ...how, ...confirm }),
    groupAccounts: (id, q) => list(B + `groups/${enc(id)}/members` + query(q, { kind: "account" }), "members"),
    groupProfiles: (id, q) => list(B + `groups/${enc(id)}/members` + query(q, { kind: "profile" }), "members"),
    changeMembers: (id, change, confirm) => http("POST", B + `groups/${enc(id)}/members`, { ...change, ...confirm }),
    previewChange: (change) => http("POST", B + "preview", { change }),
    countChange: async (change, accounts) => (await http<{ accounts: ChangeCount[] }>("POST", B + "preview", { change, accounts })).accounts,
    pendingChanges: async () => (await get<{ changes: PendingChange[] }>(B + "changes")).changes,
    async cancelChange(id, confirm) {
      await http("POST", B + `changes/${enc(id)}/cancel`, confirm);
    },
  };
}
