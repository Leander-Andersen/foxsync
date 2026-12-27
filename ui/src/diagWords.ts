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
