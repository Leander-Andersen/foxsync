// The whole list of what an event may say (DESIGN section 101). The same lists as agent/internal/diag/types.go: there
// the type has no room for text, here everything that is not listed is dropped.

export const STEPS = ["start", "key", "sync", "push", "pull", "apply", "first_transfer", "merge", "login", "update_check", "update_install"];
export const CODES = ["other", "crashed", "offline", "timeout", "server_error", "refused", "login_refused", "account_disabled", "too_old", "quota", "disk_full", "no_permission", "blocked", "program_missing", "program_changed", "file_missing", "file_unreadable", "db_locked", "db_damaged", "browser_running", "changed_meanwhile", "key_missing", "bad_download", "conflict", "slow"];
export const KINDS = ["pref", "bookmark", "look", "extension", "extension-data", "keyed-json", "file", "database"];
export const BROWSERS = ["none", "firefox", "waterfox", "chromium", "chrome", "brave", "vivaldi", "edge", "opera", "operagx"];
export const OSES = ["other", "linux", "windows"];
export const ARCHES = ["other", "amd64", "arm64", "arm"];
export const VERSION_RE = /^\d{1,4}\.\d{1,4}\.\d{1,4}(-b\.\d{1,3}|-dev)?$/;
const OS_VERSION_RE = /^\d{1,7}(\.\d{1,7}){0,2}$/;

export interface Event {
  at: number; // unix ms
  version: string;
  os: string;
  os_version: string;
  arch: string;
  browser: string;
  step: string;
  code: string;
  kind: string; // "" = none
  count: number;
  duration_ms: number;
  files: number;
  bytes: number;
  memory_mb: number;
  id: number; // 0 = none; a number that only tells a report sent twice
}

const listed = (list: string[], v: unknown, other: string): string => (typeof v === "string" && list.includes(v) ? v : other);

/** A whole number from 0, at most `max`, with two leading digits. */
function num(v: unknown, max: number): number {
  if (typeof v !== "number" || !Number.isFinite(v) || v <= 0) return 0;
  let n = Math.min(Math.floor(v), max);
  let p = 1;
  while (n / p >= 100) p *= 10;
  return Math.round(n / p) * p;
}

/** What is kept of one reported event; null when it names no known step or has no usable time or version. */
export function parseEvent(v: unknown, now: number): Event | null {
  if (typeof v !== "object" || v === null || Array.isArray(v)) return null;
  const e = v as Record<string, unknown>;
  const step = listed(STEPS, e.step, "");
  const t = typeof e.time === "number" && Number.isSafeInteger(e.time) ? e.time * 1000 : 0;
  // a computer that was offline sends late; one with a wrong clock is put at the arrival
  if (!step || t <= 0 || typeof e.version !== "string" || !VERSION_RE.test(e.version)) return null;
  return {
    at: t > now || t < now - 30 * 86_400_000 ? now : t,
    version: e.version,
    os: listed(OSES, e.os, "other"),
    os_version: typeof e.os_version === "string" && OS_VERSION_RE.test(e.os_version) ? e.os_version : "0",
    arch: listed(ARCHES, e.arch, "other"),
    browser: listed(BROWSERS, e.browser, "none"),
    step,
    code: listed(CODES, e.code, "other"),
    kind: listed(KINDS, e.kind, ""),
    count: Math.max(1, num(e.count, 1_000_000)),
    duration_ms: num(e.duration_ms, 86_400_000),
    files: num(e.files, 1e9),
    bytes: num(e.bytes, 1e14),
    memory_mb: num(e.memory_mb, 1e6),
    id: typeof e.id === "number" && Number.isSafeInteger(e.id) && e.id > 0 ? e.id : 0,
  };
}

// ---- the detailed level: the same lists as agent/internal/diag/detail.go ----

export const DETAIL_STEPS = ["scan", "upload", "download", "apply", "push", "pull", "first_transfer", "update_check", "update_download", "update_place", "update_restart"];
export const RESULTS = ["ok", "nothing", "failed"];
export const FAMILIES = ["none", "firefox", "chromium"];
export const LAYERS = ["none", "common", "native", "mapped"];
export const KIND_COUNTS = ["bookmarks", "history", "settings", "extensions", "files"];
export const WHY = ["in_use", "unreadable", "excluded", "too_large"];
/** The numbers of a step beside its counts, with the most each may be. */
const AMOUNTS: Record<string, number> = {
  duration_ms: 86_400_000, bytes: 1e14, requests: 1e9, parallel: 1e3, read_ms: 86_400_000, encrypt_ms: 1e10, server_ms: 1e10, transfer_ms: 86_400_000, apply_ms: 86_400_000,
};

/** A step as it is stored and shown: built from the lists and numbers above, nothing else of what was sent. */
export interface Step {
  at: number;
  version: string;
  step: string;
  result: string;
  code: string; // "" unless it failed
  browser: string;
  family: string;
  layer: string;
  run: number;
  seq: number;
  id: number;
  data: Record<string, unknown>;
}

const whole = (v: unknown): number => (typeof v === "number" && Number.isSafeInteger(v) && v > 0 ? v : 0);

function counts(v: unknown, names: string[]): Record<string, number> {
  const o = typeof v === "object" && v !== null && !Array.isArray(v) ? (v as Record<string, unknown>) : {};
  const out: Record<string, number> = {};
  for (const k of names) {
    const n = num(Object.hasOwn(o, k) ? o[k] : 0, 1e9);
    if (n) out[k] = n;
  }
  return out;
}

/** What is kept of one reported step; null when it names no known step or has no usable time or version. */
export function parseStep(v: unknown, now: number): Step | null {
  if (typeof v !== "object" || v === null || Array.isArray(v)) return null;
  const e = v as Record<string, unknown>;
  const step = listed(DETAIL_STEPS, e.step, "");
  const t = whole(e.time) * 1000;
  if (!step || !t || typeof e.version !== "string" || !VERSION_RE.test(e.version)) return null;
  const result = listed(RESULTS, e.result, "failed");
  const data: Record<string, unknown> = {
    os: listed(OSES, e.os, "other"),
    os_version: typeof e.os_version === "string" && OS_VERSION_RE.test(e.os_version) ? e.os_version : "0",
    arch: listed(ARCHES, e.arch, "other"),
    found: counts(e.found, KIND_COUNTS),
    left_out: counts(e.left_out, KIND_COUNTS),
    uploaded: counts(e.uploaded, KIND_COUNTS),
    written: counts(e.written, KIND_COUNTS),
    why: counts(e.why, WHY),
  };
  for (const [k, max] of Object.entries(AMOUNTS)) {
    const n = num(e[k], max);
    if (n) data[k] = n;
  }
  return {
    at: t > now || t < now - 30 * 86_400_000 ? now : t,
    version: e.version,
    step,
    result,
    code: result === "failed" ? listed(CODES, e.code, "other") : "",
    browser: listed(BROWSERS, e.browser, "none"),
    family: listed(FAMILIES, e.family, "none"),
    layer: listed(LAYERS, e.layer, "none"),
    run: whole(e.run),
    seq: Math.min(whole(e.seq), 100_000),
    id: whole(e.id),
    data,
  };
}
