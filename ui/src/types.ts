/** A browser. The Firefox family is firefox + waterfox, the Chromium family chromium, chrome, brave, vivaldi, edge (DESIGN section 53). */
export type Family = "firefox" | "waterfox" | "chromium" | "chrome" | "brave" | "vivaldi" | "edge";
export type Layer = "common" | Family;
export const GECKO_FAMILIES: Family[] = ["firefox", "waterfox"];
export const CHROMIUM_FAMILIES: Family[] = ["chromium", "chrome", "brave", "vivaldi", "edge"];
export const LAYERS: Layer[] = ["common", ...GECKO_FAMILIES, ...CHROMIUM_FAMILIES];
export const FAMILIES: Family[] = [...GECKO_FAMILIES, ...CHROMIUM_FAMILIES];
/** The browsers a synced profile can live in: its own browser family (a profile never links across families). */
export const familiesOf = (p: { family?: string } | undefined | null): Family[] => (p?.family === "chromium" ? CHROMIUM_FAMILIES : GECKO_FAMILIES);

export interface LayerInfo {
  head: string | null;
  last_commit_at: number | null;
  /** the device that made the current head commit (server record) */
  last_commit_device_id?: string | null;
  last_commit_device?: string | null;
  size: number | null;
  commits: number;
}
export interface ProfileInfo {
  id: string;
  name: string;
  /** the account key this profile is encrypted with */
  key_id?: string | null;
  created_at: number;
  deleted_at: number | null;
  /** "gecko" (Firefox, Waterfox) or "chromium"; absent from an older server = gecko */
  family?: "gecko" | "chromium";
  layers: Record<Layer, LayerInfo>;
}
export interface GuardState {
  flagged: boolean;
  opened_by: Family | null;
  restored: boolean;
}
export interface VariantInfo {
  profile_id: string;
  family: Family;
  local_name: string;
  last_push_at: number | null;
  last_apply_at: number | null;
  pending_remote: boolean;
  in_use: boolean;
  guard: GuardState | null;
  conflicts: number;
  reported_at: number;
}
export interface DeviceInfo {
  id: string;
  name: string;
  /** the computer's public key (absent from an older server) */
  pubkey?: string;
  created_at: number;
  last_seen_at: number | null;
  /** when this device last finished a sync cycle (its own report) */
  last_sync_at?: number | null;
  revoked_at: number | null;
  /** the agent version this computer reported on its last request (null: older than 0.11 or never) */
  agent_version?: string | null;
  agent_version_at?: number | null;
  /** this computer is below the minimum version for syncing changes (DESIGN section 58) */
  too_old_to_sync?: boolean;
  /** key ids this device holds (may be absent from an older server) */
  key_ids?: string[];
  has_wrapped_key: boolean;
  variants: VariantInfo[];
}
export interface Enrollment {
  user_code: string;
  name: string;
  pubkey: string;
  created_at: number;
  expires_at: number;
}
/** Use of the account's limits (0.8.0, DESIGN section 32). Older servers do not send it. */
export interface Usage {
  storage_bytes_used: number;
  storage_bytes_limit: number;
  storage_bytes_overridden: boolean;
  commits_today: number;
  commits_per_day_limit: number;
  /** this account's own storage growth over the last 14 days, bytes per day (servers from 0.10.0) */
  growth_bytes_per_day?: number;
  /** UTC date (YYYY-MM-DD) the storage limit would be reached at that pace; null when it is not growing or far away */
  full_by?: string | null;
  /** the backup retention in force for the account (0.9.0 and later servers) */
  retention?: { rules: { keep_last: number; keep_hourly: number; keep_daily: number; keep_weekly: number; keep_monthly: number; keep_yearly: number }; rules_overridden?: boolean } | null;
}
/** What the approver sees before approving a pending device. */
export interface EnrollPreview {
  user_code: string;
  name: string;
  created_at: number;
  expires_at: number;
  /** two letters, null when the server could not tell */
  country: string | null;
  fingerprint: string;
}
export interface AccountSummary {
  id: string;
  usage?: Usage;
  name: string;
  primary_key_id: string | null;
  key_ids: string[];
  /** "Ask my computers to sync": server time of the last request */
  sync_requested_at?: number | null;
  sync_settings?: { push_every_min: number | null; poll_every_min: number | null; paused: boolean; auto_update?: boolean | null };
}
export interface KeyNeed {
  profile_id: string;
  name: string;
  key_id: string;
}
/** Local mode: the keyring as this device sees it. */
/** A key the server offered that this computer does not trust yet (DESIGN section 31). */
export interface PendingKey {
  key_id: string;
  /** key check code: the sharing computer shows the same one */
  code: string;
  /** this computer trusts no key at all yet */
  first?: boolean;
}
export interface KeyReport {
  unconfirmed?: PendingKey[];
  /** why the server's primary key id was not adopted, or changed */
  primary_note?: string;
  held: string[];
  account_keys: string[];
  primary_key_id: string;
  has_key: boolean;
  added: string[];
  needs: KeyNeed[];
}
/** Local mode: one recovery key this device can show. */
export interface RecoveryKeyInfo {
  key_id: string;
  primary: boolean;
  key: string;
}
export interface Overview {
  now: number;
  account?: AccountSummary | null;
  /** local mode only */
  keys?: KeyReport | null;
  /** local mode only: when this computer last talked to the server / last finished a sync (unix ms, 0 = never) */
  checked_at?: number;
  last_sync_at?: number;
  profiles: ProfileInfo[];
  devices: DeviceInfo[];
  enrollments: Enrollment[];
  /** local mode only: the linked profiles of this computer */
  local?: LocalMapping[];
  /** local mode only: this computer is paused; the account pause as this computer last heard of it */
  paused?: boolean;
  account_paused?: boolean;
  /** local mode only: deleted synced profiles this computer unlinked (DESIGN section 24) */
  notices?: DeletedNotice[];
}

export interface Snapshot {
  id: string;
  parent_id: string | null;
  merge_parent_id: string | null;
  device_id: string;
  device_name: string | null;
  created_at: number;
  size: number;
  layer: Layer;
}
export interface HistoryPage {
  snapshots: Snapshot[];
  head: string | null;
  next_before: string | null;
}

// ---- local mode ----
/** Admin: which agent version the computers run (GET /app/api/admin/update-target). */
export interface UpdateTargetState {
  target: { version: string | null; rollback: boolean; source: "set" | "default"; stale: boolean };
  /** what the two channels resolve to now */
  channels: { main: string | null; beta: string | null };
  /** the channel every computer follows, unless an administrator set another for its account */
  server_channel: UpdateChannel;
  /** the lock (null = none) */
  stored: { version: string; rollback: boolean } | null;
  default_version: string | null;
  available: { version: string; plain: boolean; min_version: string | null; published_at: string | null }[];
  devices_by_version: { version: string | null; count: number }[];
  /** the minimum agent version for syncing changes (DESIGN section 58); absent on an older server */
  commit_floor?: { main: string | null; beta: string | null; main_default: string | null; main_chosen: string | null; main_options: string[] };
}
export interface UpdateInfo {
  current: string;
  /** the version the server wants this computer to run, and what this computer does about it */
  target?: string;
  rollback?: boolean;
  floor?: string;
  action?: "up_to_date" | "update" | "stay_older" | "rollback" | "below_floor";
  status?: string;
  status_text?: string;
  /** "beta (server)", "beta (set for this account by the administrator)", "locked by the administrator to ..." */
  channel_text?: string;
  commit?: string;
  latest?: string;
  newer?: boolean;
  unsupported?: boolean;
  min_version?: string;
  published_at?: string;
  dev?: boolean;
  signing_configured?: boolean;
  error?: string;
}
export interface LocalStatus {
  mode: "local";
  version: string;
  commit?: string;
  enrolled: boolean;
  unlocked: boolean;
  key_ids?: string[];
  server: string;
  device_id: string;
  device_name: string;
  daemon_running: boolean;
  /** the owner removed the background service on purpose (foxsync uninstall-service): foxsync does not start it by itself */
  service_optout?: boolean;
  /** first-run walkthrough step this device is at ("" = fully set up) */
  stage?: SetupStage;
  paused?: boolean;
  account_paused?: boolean;
  update_pending?: PendingUpdate | null;
  checked_at?: number;
  last_sync_at?: number;
  /** synced profiles deleted on the server whose local profile was unlinked and kept (DESIGN section 24) */
  notices?: DeletedNotice[];
  /** keys the server offered that this computer does not trust yet (key pinning, DESIGN section 31) */
  pending_keys?: { key_id: string; code: string }[];
  /** the daemon was refused by a usage limit (plain-language message), until its next successful sync */
  quota?: { quota: string; limit: number; used: number; message: string; at: number; retry_at: number } | null;
  linked: number;
  policy: { version: number; excluded: { match: string; why: string }[]; retention: { keep_all_days: number; keep_daily_days: number } };
}
export type SetupStage = "" | "server" | "enroll" | "key" | "recovery" | "profiles" | "account";
export interface OnboardInfo {
  state: "idle" | "waiting_approval" | "denied" | "expired" | "key_wait" | "done" | "error" | "revoked" | "other_account";
  /** the address of this attempt */
  server?: string;
  /** this attempt moves a set-up computer to another address */
  changing?: boolean;
  /** the account that approved this computer, and for other_account the one its linked profiles belong to */
  account?: string;
  old_account?: string;
  user_code?: string;
  approve_url?: string;
  expires_at?: number;
  fingerprint?: string;
  device_name?: string;
  message?: string;
  /** keys the server offered while this computer waits for its first key; the owner confirms the check code */
  pending_keys?: PendingKey[];
}
export interface SetupState {
  stage: SetupStage;
  server: string;
  enrolled: boolean;
  device_name: string;
  /** a new approval was asked for and the earlier one still works */
  can_go_back?: boolean;
  onboarding: OnboardInfo;
  recovery_key?: string;
  key_id?: string;
}
export interface SetupItem {
  path: string;
  mode: "new" | "existing";
  name?: string;
  to?: string;
}
export interface SetupItemResult {
  path: string;
  ok: boolean;
  logical_id?: string;
  error?: string;
  code?: string;
  detail?: string;
}
export interface LocalProfile {
  family: Family;
  root: string;
  path: string;
  name: string;
  /** profile group (selectable profiles) store id; name is then the group name */
  group?: string;
  default: boolean;
  exists: boolean;
  empty?: boolean;
  legacy?: boolean;
  /** a profile-looking folder that neither profiles.ini nor a Profile Groups store lists */
  unregistered?: boolean;
  /** listed in profiles.ini only, while the browser has a Profile Groups store: its profile switcher does not show it */
  not_in_switcher?: boolean;
  in_use: boolean;
  in_use_why?: string;
  logical_id?: string;
  logical_name?: string;
  last_version?: string;
  guard?: { seen: Family; expected: Family; restored: boolean };
}
export interface LocalMapping {
  logical_id: string;
  family: Family;
  local_name: string;
  path: string;
  in_use: boolean;
  guard: GuardState | null;
  /** the first transfer this profile still waits for: it joins a synced profile that has data once the browser is closed */
  join?: "adopt" | "merge";
  /** the synced bookmarks are added once the browser has started once */
  bookmarks_pending?: boolean;
  /** files the last sync could not read and left out, e.g. "skipped suggest.sqlite: cannot be read (...)" */
  skipped?: string[];
}
export interface ValueView {
  present: boolean;
  text?: string;
  title?: string;
  url?: string;
  size?: number;
  /** file conflicts: mtime (unix seconds), short content id, and the text of small text files */
  mtime?: number;
  content_id?: string;
  body?: string;
  /** "look" conflicts: picker icon and colours plus the browser theme */
  look?: LookView;
}
export interface LookView {
  avatar: string;
  avatar_image?: string;
  theme_id: string;
  theme_name: string;
  theme_fg?: string;
  theme_bg?: string;
  from?: string;
  family?: Family;
}
export interface Conflict {
  id: string;
  layer: Layer;
  snapshot: string;
  kind: string;
  key: string;
  kept: "local" | "remote";
  at: number;
  current: ValueView;
  other: ValueView;
  can_swap: boolean;
  note?: string;
  /** fingerprint of the whole value in use, to notice that it changed since it was shown */
  current_hash?: string;
  /** decided by the rule of its kind: nothing needs the owner, it is listed so it can be looked at and swapped */
  auto?: boolean;
  rule_kind?: string;
  rule?: string;
  /** when the kept and the other value were changed (unix seconds) */
  kept_at?: number;
  other_at?: number;
}
/** How real conflicts of one kind are decided on this computer (DESIGN section 50). */
export interface ConflictRule {
  kind: string;
  title: string;
  rule: string;
  default: "auto" | "ask";
  mode: "auto" | "ask";
}
export interface ConflictGroup {
  profile_id: string;
  name: string;
  conflicts: Conflict[];
}
export interface BookmarkNode {
  guid: string;
  title: string;
  url?: string;
  folder: boolean;
  children?: BookmarkNode[];
}
export interface LayerContent {
  layer: Layer;
  snapshot: string;
  created_at: number;
  size: number;
  pref_count: number;
  prefs: { name: string; value: string }[];
  bookmarks: BookmarkNode[];
  bookmark_count: number;
  folder_count: number;
  extensions: { id: string; name: string; version: string; layer: Layer; why: string; active: boolean; xpi_size: number; storage_size: number }[];
  files: { path: string; size: number }[];
}
export interface AwaitingDevice {
  id: string;
  name: string;
  pubkey: string;
  approved_at: number;
  missing?: string[];
}
export interface ShareResult {
  ok: boolean;
  shared: string[];
  skipped: string[];
  notes: string[];
  /** the other computer has not registered its own key copy yet: the key is shared automatically once it has */
  pending?: boolean;
  /** key check codes of the keys shared: compare with what the new computer shows */
  codes?: { key_id: string; code: string }[];
}
/** One entry of the agent's "Add to browser" queue (agent/internal/localui/addqueue.go). */
export interface QueueItemDto {
  id: number;
  logical_id: string;
  name: string;
  family: Family;
  state: "waiting" | "working" | "done" | "failed";
  line: string;
  error?: string;
  /** what is left to do after a finished add: add-ons to sign in to */
  notes?: string[];
}
/** A proposed check value for an old key, grouped by value (several groups for one key: the devices disagree). */
export interface PendingVerifier {
  key_id: string;
  hash_prefix: string;
  votes: number;
  devices: { device_id: string; device_name: string; fingerprint?: string }[];
  disagree: boolean;
  /** none of these computers has a copy on the server: only the owner can vouch for the value */
  unregistered?: boolean;
  created_at: number;
}
export interface JobState {
  id: string;
  kind: string;
  state: "running" | "done" | "error";
  progress: string[];
  result?: any;
  error?: { code: string; message: string };
}
export interface UiConfig {
  mode: "remote" | "local";
  version?: string | null;
  origin?: string;
  /** remote mode: what the computers are given (the main and beta channels, or the administrator's lock) */
  main?: string | null;
  beta?: string | null;
  locked?: string | null;
  /** remote mode: the channel the server follows */
  server_channel?: UpdateChannel;
}

// ---- remote mode: session and admin ----
export type SignupState = "none" | "pending" | "denied";
export interface Session {
  email: string;
  account: { id: string; name: string; primary_key_id: string | null; has_key: boolean; disabled: boolean } | null;
  is_admin: boolean;
  signup: SignupState;
}
export interface AdminAccountRow {
  id: string;
  name: string;
  primary_key_id: string | null;
  disabled_at: number | null;
  created_at: number;
  identities: string[];
  device_count: number;
  profile_count: number;
  bytes: number;
  /** administrator override of the storage limit; null = the default */
  quota_bytes?: number | null;
  /** administrator override of the update channel for this account (testing); null = follow the server */
  update_channel?: UpdateChannel | null;
  last_seen_at: number | null;
}
export interface AdminAccount {
  id: string;
  name: string;
  primary_key_id: string | null;
  disabled_at: number | null;
  created_at: number;
  quota_bytes?: number | null;
  update_channel?: UpdateChannel | null;
  used_bytes?: number;
  quota_default_bytes?: number;
  identities: { email: string; created_at: number; last_login_at: number | null }[];
  devices: { id: string; name: string; created_at: number; last_seen_at: number | null; revoked_at: number | null; agent_version?: string | null }[];
  profiles: { id: string; name: string; key_id: string | null; created_at: number; deleted_at: number | null; /** a deleted one: when it is removed for good */ remove_at?: number | null }[];
  keys: { key_id: string; created_at: number; /** how the check value was set: null = at creation; only 'votes' and 'accept' can be reset */ verifier_source?: "votes" | "accept" | null }[];
}
export interface SignupRequest {
  email: string;
  status: "pending" | "approved" | "denied";
  created_at: number;
  decided_at: number | null;
  decided_by: string | null;
}
export interface AdminEntry {
  email: string;
  added_by: string | null;
  added_at: number | null;
  bootstrap: boolean;
  removable: boolean;
}
export interface AuditEntry {
  id: string;
  at: number;
  actor_email: string | null;
  action: string;
  target: string | null;
  detail: unknown;
}
export interface AuditPage {
  entries: AuditEntry[];
  next_before: string | null;
}

// ---- 0.5.0: sync results, settings, profile management ----
export interface SyncVariantResult {
  path: string;
  name: string;
  logical_id?: string;
  logical_name: string;
  family: Family;
  layers: { layer: string; status: string; detail?: string; deferred?: string[] }[];
  deferred?: string[];
  warnings?: string[];
  applied: boolean;
  note?: string;
  uploaded?: string;
  downloaded?: string;
  kind?: "error" | "conflict" | "uploaded" | "downloaded" | "both" | "nothing" | "deferred";
  error?: string;
  conflict?: boolean;
}
/** A finished sync (one profile or all), kept on the page with its time. */
export interface SyncReport {
  at: number;
  ok: boolean;
  /** what ran: "all" or a logical profile id */
  scope: string;
  variants: SyncVariantResult[];
  skipped?: { path: string; name: string; why: string }[];
  error?: string;
}
export interface EffectiveInterval {
  minutes: number;
  source: string;
}
/** Local GUI: "install updates automatically" after the precedence (server policy > this device > account > default on). */
export interface AutoUpdateEffective {
  on: boolean;
  source: string;
  account: boolean | null;
  device: DeviceAutoUpdate;
  policy_off: boolean;
}
export type DeviceAutoUpdate = "account" | "always" | "never";
export type UpdateChannel = "main" | "beta";
/** The channel the server last told this computer, and the administrator's lock when there is one. */
export interface ChannelEffective {
  /** "" until the server has announced one */
  name: UpdateChannel | "";
  /** "server" or "account" (the administrator set it for this account) */
  source: string;
  locked: boolean;
  locked_to?: string;
  /** "beta (server)", "beta (set for this account by the administrator)" or "locked by the administrator to 0.11.0-b.2" */
  text: string;
}
/** A newer release the background sync found and that is not installed. */
export interface PendingUpdate {
  version: string;
  checked_at?: number;
}
export interface SyncSettings {
  push_every_min: number | null;
  poll_every_min: number | null;
  paused: boolean;
  /** the account's "install updates automatically"; null = not set = on */
  auto_update?: boolean | null;
  /** local GUI only */
  auto_update_effective?: AutoUpdateEffective;
  /** local GUI only */
  update_channel_effective?: ChannelEffective;
  update_pending?: PendingUpdate | null;
  /** local GUI only: days the trash keeps deleted profile folders on this computer; 0 = forever (default) */
  trash_days?: number;
  effective_push?: EffectiveInterval;
  effective_poll?: EffectiveInterval;
  fetched_at?: number;
  offline?: boolean;
  bounds?: { push_every_min: number[]; poll_every_min: number[] };
  defaults?: { push_every_min: number; poll_every_min: number; auto_update?: boolean };
}
export interface NewProfileResult {
  path: string;
  name: string;
  family: Family;
  root: string;
  warnings?: string[];
}
export interface DeleteProfileResult {
  name: string;
  family: Family;
  path: string;
  trash: string;
  ini_backup: string;
  unlinked?: string;
  /** with "also delete the synced copy": the web app page where the owner confirms it, and whether a browser was opened on it */
  server_url?: string;
  server_opened?: boolean;
}

export interface DeletedNotice {
  id: string;
  logical_id: string;
  logical_name: string;
  path: string;
  family: Family;
  local_name?: string;
  /** unix ms, as the server recorded it (0 / missing = not known) */
  deleted_at?: number;
  detected_at: number;
}

export interface TrashEntry {
  entry: string;
  name: string;
  family: Family;
  dir: string;
  root?: string;
  trashed_at?: number;
  path: string;
  /** bytes in the folder */
  size: number;
  /** the synced profile it was linked to when it was deleted (restoring links it again) */
  logical_id?: string;
  synced_name?: string;
}

export interface RestoreTrashResult {
  name: string;
  family: Family;
  path: string;
  relinked?: boolean;
  synced_name?: string;
  link_note?: string;
}

export interface PurgeTrashResult {
  deleted: number;
  bytes: number;
  note?: string;
}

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
export interface RetentionPreviewAccount {
  account_id: string;
  name: string;
  used_bytes: number;
  projected_bytes: number;
  head_bytes: number;
  freed_bytes: number;
  limit_bytes: number;
  rules: Rules;
  snapshots_now: number;
  snapshots_after: number;
  removed_by_rules: number;
  removed_by_limit: number;
  growth_bytes_per_day: number;
  full_by: string | null;
}
export interface RetentionPreview {
  generated_at: number;
  accounts: RetentionPreviewAccount[];
  totals: { snapshots_removed: number; freed_bytes: number };
}
export interface CleanupResult {
  snapshots_removed: number;
  removed_by_rules: number;
  removed_by_limit: number;
  blobs_deleted: number;
  bytes_before: number;
  bytes_after: number;
}
