export type Family = "firefox" | "waterfox";
export type Layer = "common" | "firefox" | "waterfox";
export const LAYERS: Layer[] = ["common", "firefox", "waterfox"];
export const FAMILIES: Family[] = ["firefox", "waterfox"];

export interface LayerInfo {
  head: string | null;
  last_commit_at: number | null;
  size: number | null;
  commits: number;
}
export interface ProfileInfo {
  id: string;
  name: string;
  created_at: number;
  deleted_at: number | null;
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
  created_at: number;
  last_seen_at: number | null;
  revoked_at: number | null;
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
export interface Overview {
  now: number;
  profiles: ProfileInfo[];
  devices: DeviceInfo[];
  enrollments: Enrollment[];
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
  server: string;
  device_id: string;
  device_name: string;
  daemon_running: boolean;
  linked: number;
  policy: { version: number; excluded: { match: string; why: string }[]; retention: { keep_all_days: number; keep_daily_days: number } };
}
export interface LocalProfile {
  family: Family;
  root: string;
  path: string;
  name: string;
  default: boolean;
  exists: boolean;
  empty?: boolean;
  legacy?: boolean;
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
  extensions: { id: string; name: string; version: string; layer: Layer; why: string; active: boolean }[];
  files: { path: string; size: number }[];
}
export interface AwaitingDevice {
  id: string;
  name: string;
  pubkey: string;
  approved_at: number;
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
  version?: string;
  origin?: string;
}
