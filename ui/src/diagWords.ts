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
const KINDS: Record<string, string> = {
  pref: "browser settings", bookmark: "bookmarks", look: "appearance", extension: "add-ons", "extension-data": "add-on data",
  "keyed-json": "lists kept by the browser", file: "files", database: "databases",
};
const SYSTEMS: Record<string, string> = { linux: "Linux", windows: "Windows", other: "Another system" };

const of = (list: Record<string, string>) => (v: string) => (Object.hasOwn(list, v) ? list[v]! : v);
export const stepWords = of(STEPS);
export const codeWords = of(CODES);
export const kindWords = of(KINDS);
export const systemWords = of(SYSTEMS);
/** A duration as people say it: "400 ms", "12 s", "3 min". */
export const tookWords = (ms: number) => (ms < 1000 ? `${ms} ms` : ms < 120_000 ? `${Math.round(ms / 100) / 10} s` : `${Math.round(ms / 60_000)} min`);
