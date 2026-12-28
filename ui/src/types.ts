/** A browser. The Firefox family is firefox + waterfox, the Chromium family chromium, chrome, brave, vivaldi, edge, opera, operagx (DESIGN section 53). */
export type Family = "firefox" | "waterfox" | "chromium" | "chrome" | "brave" | "vivaldi" | "edge" | "opera" | "operagx";
/** "mapped" holds settings some browsers share under a name of their own (DESIGN section 119). */
export type Layer = "common" | "mapped" | Family;
export const GECKO_FAMILIES: Family[] = ["firefox", "waterfox"];
export const CHROMIUM_FAMILIES: Family[] = ["chromium", "chrome", "brave", "vivaldi", "edge", "opera", "operagx"];
/** Browsers that have one profile: it can be linked, no further one made (discover.SingleProfile). */
export const SINGLE_PROFILE: Family[] = ["opera", "operagx"];
export const LAYERS: Layer[] = ["common", ...GECKO_FAMILIES, ...CHROMIUM_FAMILIES, "mapped"];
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
  /** a server older than the page does not name every browser */
  layers: Partial<Record<Layer, LayerInfo>>;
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
  /** an administrator blocked it (0.13): it cannot be connected again */
  blocked?: boolean;
  /** the agent version this computer reported on its last request (null: older than 0.11 or never) */
  agent_version?: string | null;
  agent_version_at?: number | null;
  /** this computer is below the minimum version for syncing changes (DESIGN section 58) */
  too_old_to_sync?: boolean;
  /** key ids this device holds (may be absent from an older server) */
  key_ids?: string[];
  /** when the computer itself last said which keys it has (null: never; absent from an older server) */
  keys_reported_at?: number | null;
  /** the keys it has shown to have itself; a copy sent to it (key_ids) does not show that it was taken into use */
  proven_key_ids?: string[];
  has_wrapped_key: boolean;
  variants: VariantInfo[];
  /** what it said about its own state (null: it cannot say; absent: an older server) */
  health?: ComputerHealth | null;
}
export interface ComputerHealth {
  at: number;
  codes: { code: string; since: number; why?: string }[];
}
export interface LocalProblem {
  code: string;
  level: "ok" | "attention" | "broken";
  since?: number;
  text: string;
  fix: string;
  action?: "repair" | "retry_update" | "retry_sync";
  why?: string;
}
/** One thing Repair looked at (Linux and macOS). */
export interface RepairPoint {
  name: string;
  result: "fine" | "fixed" | "failed";
  text: string;
}

export interface LocalHealth {
  level: "ok" | "attention" | "broken";
  problems: LocalProblem[];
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
  /** an administrator blocked this computer: it was turned away */
  blocked?: boolean;
  /** why blocks may not catch this one: they do not work now, or the computer sent nothing to check */
  warning?: "blocks_off" | "no_hardware" | null;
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
  /** this computer trusts no key at all yet */
  first?: boolean;
}
export interface KeyReport {
  unconfirmed?: PendingKey[];
  /** check codes of the keys held here, to be typed on another computer (local app) */
  codes?: { key_id: string; code: string }[];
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
  /** local mode only: this computer */
  device_id?: string;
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
export interface SignInState {
  asked: boolean;
  on: boolean;
  present: boolean;
  off_in_windows: boolean;
  /** an older install that starts from its scheduled task */
  task: boolean;
}

export interface LocalStatus {
  /** the synced profiles this computer has, known without the server */
  linked_profiles?: { name: string; family: Family }[];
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
  /** when the background sync was last heard from (0 = never) */
  daemon_seen_at?: number;
  /** the owner removed the background service on purpose (foxsync uninstall-service): foxsync does not start it by itself */
  service_optout?: boolean;
  /** Windows only (null elsewhere): starting foxsync at sign-in, which is the person's answer */
  sign_in?: SignInState | null;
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
  pending_keys?: { key_id: string }[];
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
  /** denied because an administrator blocked this computer */
  blocked?: boolean;
  /** keys the server offered while this computer waits for its first key; the owner confirms the check code */
  pending_keys?: PendingKey[];
}
export interface SetupState {
  stage: SetupStage;
  server: string;
  /** an administrator set the address (absent: no) */
  server_fixed?: boolean;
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
export interface StoreItem {
  id: string;
  kind: "extension" | "theme" | "edge";
  /** as the browser showed it where it was added; empty = not known */
  name: string;
  state: "installed" | "waiting" | "by-hand";
  link: string;
  why?: string;
}
export interface StoreStatus {
  auto: boolean;
  /** this system installs nothing by itself (Windows) */
  list_only?: boolean;
  note?: string;
  items: StoreItem[];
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
  /** why foxsync offers no Delete for it (Chrome family) */
  no_delete?: string;
  /** extensions from a browser's store (linked Chrome-family profiles on Linux) */
  store?: StoreStatus;
  /** adding the history of the other Chrome-family browsers (linked Chrome-family profiles) */
  other_history?: { on: boolean; note?: string };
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
  /** who saved each side, when the history can tell */
  current_from?: { by?: string; when?: number };
  other_from?: { by?: string; when?: number };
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
  /** remote mode, when a release without Windows programs exists: those versions, and what Windows computers are given */
  linux_only?: string[];
  windows?: { main: string | null; beta: string | null };
}

// ---- remote mode: session and admin ----
export type SignupState = "none" | "pending" | "denied";
export interface Session {
  /** a denied sign-up: from when it can be asked again */
  signup_retry_at?: number;
  email: string;
  account: { id: string; name: string; primary_key_id: string | null; has_key: boolean; disabled: boolean } | null;
  is_admin: boolean;
  signup: SignupState;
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

export interface OwnDeletion {
  allowed: boolean;
  /** allowed, but no code can be mailed */
  no_mail?: boolean;
  /** not allowed: how to reach whoever is responsible, if said */
  contact?: string;
  /** one of these is typed to confirm */
  emails?: string[];
  refused?: "bootstrap_admin" | "last_admin" | "start_over_running" | "own_account" | null;
  devices?: number;
  profiles?: number;
  versions?: number;
  bytes?: number;
}
