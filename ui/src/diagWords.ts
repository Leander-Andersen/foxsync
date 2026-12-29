// The codes of a diagnostics event in words (DESIGN section 101), for the administrator's page. The lists are those of
// worker/src/diag/fields.ts; worker/test/node/diagwords.test.ts fails when one has no words here.
const STEPS: Record<string, string> = {
  start: "Starting foxsync", key: "Getting the key", sync: "Sync", push: "Upload", pull: "Download", apply: "Writing into the browser",
  first_transfer: "First transfer", merge: "Merge", login: "Sign-in", update_check: "Looking for updates", update_install: "Installing an update",
};
const CODES: Record<string, string> = {
  other: "Something else", crashed: "foxsync crashed", offline: "Server not reached", timeout: "No answer in time", server_error: "Server error",
  refused: "Refused by the server", login_refused: "Sign-in refused", account_disabled: "Account disabled", too_old: "foxsync too old",
  quota: "Storage full", disk_full: "Disk full", no_permission: "No permission", blocked: "Blocked by the system",
  program_missing: "Program file missing", program_changed: "Program file changed", file_missing: "File missing",
  file_unreadable: "File could not be read", db_locked: "Database in use", db_damaged: "Database damaged", browser_running: "Browser was open",
  changed_meanwhile: "Changed meanwhile", key_missing: "Key missing", bad_download: "Download damaged", conflict: "Conflict", slow: "Slow",
};
/** One thing to do about each. */
const ADVICE: Record<string, string> = {
  other: "Ask the person what they see, and ask them to update foxsync.",
  crashed: "Ask them to update foxsync and start it again.",
  offline: "Usually passes by itself. If it goes on, check that computer's network.",
  timeout: "Usually passes by itself. If it goes on, check that computer's network.",
  server_error: "If many computers have it, look at the server's log at Cloudflare.",
  refused: "Look at the computer's page: it may have been removed or blocked.",
  login_refused: "The computer has to be connected and approved again.",
  account_disabled: "Enable the account, or leave it if that is meant.",
  too_old: "Ask them to update foxsync, or check the oldest version that may upload under Updates.",
  quota: "Raise the person's storage limit, or ask them to remove profiles they no longer use.",
  disk_full: "Ask them to free space on that computer.",
  no_permission: "Something on that computer keeps foxsync from its files: check security software and file rights.",
  blocked: "Security software on that computer stops foxsync: allow it there.",
  program_missing: "Ask them to install foxsync again.",
  program_changed: "Ask them to install foxsync again, and check that computer for unwanted software.",
  file_missing: "Ask them to open the browser once and close it, then sync.",
  file_unreadable: "Ask them to close the browser and sync again.",
  db_locked: "Ask them to close the browser and sync again.",
  db_damaged: "Ask them to restore that browser profile from an earlier version.",
  browser_running: "Nothing to do: it is done once the browser is closed.",
  changed_meanwhile: "Nothing to do: the next sync takes it.",
  key_missing: "That computer needs the key: share it from an unlocked computer, or use the recovery key.",
  bad_download: "Usually passes by itself. If it goes on, ask them to update foxsync.",
  conflict: "Ask them to open foxsync and decide under Conflicts.",
  slow: "Nothing to do unless they complain.",
};
const KINDS: Record<string, string> = {
  pref: "browser settings", bookmark: "bookmarks", look: "appearance", extension: "add-ons", "extension-data": "add-on data",
  "keyed-json": "lists kept by the browser", file: "files", database: "databases",
};
const SYSTEMS: Record<string, string> = { linux: "Linux", windows: "Windows", other: "Another system" };

const of = (list: Record<string, string>) => (v: string) => (Object.hasOwn(list, v) ? list[v]! : v);
export const stepWords = of(STEPS);
export const codeWords = of(CODES);
export const adviceWords = (code: string) => (Object.hasOwn(ADVICE, code) ? ADVICE[code]! : ADVICE.other!);
export const kindWords = of(KINDS);
export const systemWords = of(SYSTEMS);
/** A duration as people say it: "400 ms", "12 s", "3 min". */
export const tookWords = (ms: number) => (ms < 1000 ? `${ms} ms` : ms < 120_000 ? `${Math.round(ms / 100) / 10} s` : `${Math.round(ms / 60_000)} min`);

/** What the detailed level adds, in one place for every page (the command line says the same: cmd/foxsync/diag.go). */
export const DETAILED_ADDS =
  "Also every step of syncing and updating when it goes well: how many bookmarks, history entries, settings, add-ons and files were found, left out (and why), uploaded and written, and how long each part took. Still numbers only, never names, addresses or text. It goes back to Errors by itself after 7 days.";

const DETAIL_STEPS: Record<string, string> = {
  scan: "Read the profile", upload: "Upload", download: "Download", apply: "Write into the browser", push: "Upload finished", pull: "Download finished",
  first_transfer: "First transfer finished", update_check: "Update: check", update_download: "Update: download", update_place: "Update: put in place",
  update_restart: "Update: restarted",
};
const RESULTS: Record<string, string> = { ok: "worked", nothing: "nothing to do", failed: "did not work" };
const COUNTED: Record<string, string> = { bookmarks: "bookmarks", history: "history entries", settings: "settings", extensions: "add-ons", files: "other files" };
const WHY: Record<string, string> = { in_use: "in use", unreadable: "could not be read", excluded: "not synced by the rules", too_large: "too large" };
const LAYERS: Record<string, string> = { common: "shared with all browsers", native: "this browser only", mapped: "shared between some browsers", none: "" };
export const detailStepWords = of(DETAIL_STEPS);
export const resultWords = of(RESULTS);
export const countedWords = of(COUNTED);
export const whyWords = of(WHY);
export const layerWords = of(LAYERS);

export type DiagCounts = Partial<Record<"bookmarks" | "history" | "settings" | "extensions" | "files", number>>;

/** One step of the detailed level; a number that is absent is 0. */
export interface DiagStep {
  device_id: string;
  computer: string;
  account: string;
  at: number;
  run: number;
  seq: number;
  step: string;
  result: string;
  code: string;
  browser: string;
  family: string;
  layer: string;
  version: string;
  found?: DiagCounts;
  left_out?: DiagCounts;
  uploaded?: DiagCounts;
  written?: DiagCounts;
  why?: Partial<Record<"in_use" | "unreadable" | "excluded" | "too_large", number>>;
  duration_ms?: number;
  bytes?: number;
  requests?: number;
  parallel?: number;
  read_ms?: number;
  encrypt_ms?: number;
  server_ms?: number;
  transfer_ms?: number;
  apply_ms?: number;
}

/** "3 Jan" */
export const untilWords = (ms: number) => new Date(ms).toLocaleDateString("en-GB", { day: "numeric", month: "short" });

const list = (o: Partial<Record<string, number>> | undefined, words: (k: string) => string) =>
  Object.entries(o ?? {})
    .map(([k, n]) => `${n} ${words(k)}`)
    .join(", ");

/**
 * One step as a line of facts. `found` is what the reading of the same sync found: an upload names every one of those
 * kinds, so that "found 200 bookmarks, uploaded 0" is there to see.
 */
export function stepFacts(s: DiagStep, found: DiagCounts | undefined): string[] {
  const sizes = (b: number) => (b < 1024 * 1024 ? `${Math.round(b / 1024)} KB` : `${Math.round(b / 1024 / 102.4) / 10} MB`);
  const uploaded =
    s.step === "upload" ? list({ ...Object.fromEntries(Object.keys(found ?? {}).map((k) => [k, 0])), ...s.uploaded }, countedWords) || "nothing" : "";
  const times: [string, number | undefined][] = [
    ["reading and packing", s.read_ms], ["encrypting", s.encrypt_ms], ["waiting for the server", s.server_ms],
    ["transferring", s.transfer_ms], ["writing", s.apply_ms],
  ];
  return [
    s.found && list(s.found, countedWords) && "found " + list(s.found, countedWords),
    s.left_out && list(s.left_out, countedWords) && "left out " + list(s.left_out, countedWords),
    s.why && list(s.why, whyWords) && "why: " + list(s.why, whyWords),
    uploaded && "uploaded " + uploaded,
    s.written && list(s.written, countedWords) && "wrote " + list(s.written, countedWords),
    s.duration_ms ? "took " + tookWords(s.duration_ms) : "",
    s.bytes ? sizes(s.bytes) : "",
    s.requests ? `${s.requests} ${s.requests === 1 ? "request" : "requests"}` : "",
    s.parallel ? `${s.parallel} at once` : "",
    ...times.filter(([, ms]) => ms).map(([what, ms]) => `${what} ${tookWords(ms!)}`),
  ].filter(Boolean) as string[];
}
