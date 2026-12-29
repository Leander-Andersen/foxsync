// What a foxsync server stores, why, for how long and what deletes it (design section 113). The one source of the table
// on the privacy page and in docs/PRIVACY.md. test/node/privacy.test.ts fails when a database table is in no row.
// No imports: the node tests read this file.

/**
 * Raise it when the notice changes in substance (something new is collected, a new reason, a new recipient, a longer
 * time): every person is then shown it again. Not for wording.
 */
export const PRIVACY_VERSION = 2;

export type Basis = "contract" | "interest" | "consent" | "legal";
export const BASIS: Record<Basis, string> = {
  contract: "Needed to give you the service (GDPR art. 6(1)(b))",
  interest: "Legitimate interest: keeping the service safe and working (art. 6(1)(f))",
  consent: "Your consent, which you can take back at any time (art. 6(1)(a))",
  legal: "A legal duty (art. 6(1)(c))",
};

export interface Row {
  id: string;
  what: string;
  why: string;
  basis: Basis;
  where: string;
  keep: string;
  who: string;
  /** can the server read it? */
  sealed: "Yes" | "No" | "Partly";
  gone: string;
  /** the database tables that hold it ("diag:" the diagnostics database, "object:" a Durable Object's own) */
  tables: string[];
}

const DB = "Database (Cloudflare D1, EU)";
const R2 = "File storage (Cloudflare R2, EU)";
const YOU_ADMIN = "You and the administrators";
const ACCOUNT_DELETION = "Deleting the account";

export const ROWS: Row[] = [
  {
    id: "account", what: "Your email address, the name of your account, when you first and last signed in, and the number your sign-in service gives you",
    why: "To know who may use the account", basis: "contract", where: DB, keep: "As long as the account, earlier addresses of it included", who: YOU_ADMIN, sealed: "No", gone: ACCOUNT_DELETION + " (yourself where the server allows it, or an administrator)",
    tables: ["accounts", "identities", "admins"],
  },
  {
    id: "signup", what: "A request for an account: your email address, when, and who decided", why: "So an administrator can let you in", basis: "contract",
    where: DB, keep: "Approved: as long as the account. Refused or not answered: 90 days", who: "The administrators", sealed: "No",
    gone: "The nightly clean-up, or deleting the account", tables: ["signup_requests"],
  },
  {
    id: "invites", what: "An invitation: the invited email address (and a second one, if given), name, who invited, what became of the mail",
    why: "To give that person, and nobody else, an account", basis: "interest", where: DB,
    keep: "Used: as long as the account. Withdrawn or expired (after 30 days): 90 days more, longer while the address is still on the login list", who: "The administrators", sealed: "No",
    gone: "The background job, or deleting the account", tables: ["invites", "invite_state", "mail_sends"],
  },
  {
    id: "loginlist", what: "Addresses put on, or to be put on or taken off, the Cloudflare login list", why: "Only listed addresses reach the website", basis: "interest",
    where: DB + " and Cloudflare Access", keep: "Until the entry is taken off the list", who: "The administrators", sealed: "No",
    gone: "Taking the entry off, or deleting the account", tables: ["access_list_removals", "access_list_ours", "access_list_link", "access_list_parked", "access_list_additions"],
  },
  {
    id: "computers", what: "Each computer you connect: its name, public key, operating system, foxsync version, when it was last seen and last synced",
    why: "To sync with your computers and to show them to you", basis: "contract", where: DB,
    keep: "While connected, and 90 days after removal (a blocked computer: as long as it is blocked)", who: YOU_ADMIN, sealed: "No", gone: "The nightly clean-up, or deleting the account", tables: ["devices"],
  },
  {
    id: "pairing", what: "Connecting a computer: its name, a short code, the country the request came from and a keyed fingerprint of the IP address (not the address itself)",
    why: "So you can tell the request is yours, and to stop guessing of codes", basis: "interest", where: DB, keep: "Deleted a day after the code runs out",
    who: "You (country, name); nobody sees the fingerprint", sealed: "No", gone: "The nightly clean-up, or deleting the account", tables: ["enrollments"],
  },
  {
    id: "logins", what: "Login tokens of your computers (only their fingerprints)", why: "So a computer does not have to sign in each time", basis: "contract",
    where: DB, keep: "Until they run out or the computer is removed", who: "Nobody", sealed: "Yes", gone: "Removing the computer, the nightly clean-up, deleting the account",
    tables: ["access_tokens", "refresh_tokens"],
  },
  {
    id: "content", what: "What you sync: bookmarks, history (with marks of deleted visits, so that they are not passed on), browser settings (with zoom levels and what you allowed or blocked per site), add-ons (in Chrome-family browsers their store ids and names) and their settings and data, as the sync rules allow",
    why: "This is the service", basis: "contract", where: R2,
    keep: "As long as the backup rules keep a version; a deleted profile 30 days more", who: "Only your own computers (with your keys). The server and the administrators cannot read it", sealed: "Yes",
    gone: "The backup rules, removing a deleted profile, starting over, deleting the account", tables: ["blobs", "blob_owners"],
  },
  {
    id: "profiles", what: "About what you sync: profile names, browser family, when each version was made, by which computer and how large it is",
    why: "To list your profiles and versions and to restore one", basis: "contract", where: DB,
    keep: "Versions as the backup rules say; a deleted profile 30 days more. A note that a profile was removed stays with the account", who: YOU_ADMIN, sealed: "No",
    gone: "The backup rules, removing a deleted profile, deleting the account",
    tables: ["profiles", "snapshots", "snapshot_blobs", "layer_heads", "profile_refs", "removed_profiles", "object:heads", "object:cur", "object:cur_for"],
  },
  {
    id: "reports", what: "What each computer reports about your profiles: the name of the profile on that computer, when it last synced, whether the browser is open, how many conflicts wait",
    why: "So the website can show how your computers stand", basis: "contract", where: DB, keep: "The latest report only; goes with the profile or the account", who: YOU_ADMIN, sealed: "No",
    gone: "Removing the profile, deleting the account", tables: ["device_variants", "device_bases"],
  },
  {
    id: "keys", what: "Your encryption keys, locked so that only your computers or your recovery key can open them, and which computer has which",
    why: "So a new computer can read your data", basis: "contract", where: DB, keep: "As long as the account", who: "The server stores them but cannot open them", sealed: "Yes",
    gone: "Starting over, deleting the account",
    tables: ["account_keys", "device_keys", "key_verifier_votes", "key_endorsements", "key_signs", "key_resets", "key_reset_blobs"],
  },
  {
    id: "hardware", what: "Keyed fingerprints of a computer's hardware (network card, disk, mainboard), never the numbers themselves",
    why: "So a computer an administrator blocked cannot simply connect again", basis: "interest", where: DB,
    keep: "While connected, and 90 days after removal. A block keeps its own copy until it is lifted", who: "Nobody sees the fingerprints", sealed: "Partly",
    gone: "The clean-up after 90 days, lifting a block, deleting the account (a block stays, without your account)",
    tables: ["device_hardware", "hardware_blocks", "hardware_block_parts", "hardware_exceptions", "hardware_refusals"],
  },
  {
    id: "selfcode", what: "A one-time code mailed to you before you delete your own account: a keyed fingerprint of it, when it was asked for and how often it was tried",
    why: "So that nobody else can delete your account from a browser you left signed in", basis: "contract", where: DB, keep: "A day at most", who: "Nobody", sealed: "Yes",
    gone: "The nightly clean-up, or deleting the account", tables: ["self_delete_codes"],
  },
  {
    id: "usage", what: "How much storage your account uses, per day, and how many versions were saved today", why: "Storage limits and graphs", basis: "interest",
    where: DB, keep: "Daily figures 400 days; the daily counter 2 days", who: YOU_ADMIN, sealed: "No", gone: "The nightly clean-up, deleting the account",
    tables: ["usage_daily", "commit_counts"],
  },
  {
    id: "reports", what: "A problem report you send: what you wrote, when it happened, and what the program says about itself around then (version, system, browsers and their versions, profile names and the computer's name unless left out, the state of the sync, cleaned log lines). Never keys, passwords, addresses of pages, titles or what you sync. Unlike synced data it is not encrypted",
    why: "So that the administrator can find the fault", basis: "consent", where: DB, keep: "90 days", who: "The administrators (and you: the list on the website, and the download of your data)", sealed: "No",
    gone: "The nightly clean-up after 90 days, an administrator, or deleting the account", tables: ["problem_reports"],
  },
  {
    id: "costs", what: "What your account uses of the server, per day: numbers of requests, database rows and file operations, the time spent, mails sent and log entries. Numbers only, nothing about what you sync",
    why: "To see what running the server costs, per account", basis: "interest", where: DB, keep: "Daily figures 13 months", who: "The administrators (and you, in the download of your data)", sealed: "No",
    gone: "The nightly clean-up, deleting the account", tables: ["usage_counters"],
  },
  {
    id: "rules", what: "Backup rules and groups your profiles belong to, and waiting changes to them", why: "To know which versions to keep", basis: "contract", where: DB,
    keep: "As long as the account; past changes 7 days", who: YOU_ADMIN, sealed: "No", gone: ACCOUNT_DELETION,
    tables: ["account_retention", "backup_groups", "backup_group_profiles", "backup_changes", "retention_settings"],
  },
  {
    id: "audit", what: "A log of changes: who did what and when (email address of the person or the computer's id)", why: "Security: to see who changed what", basis: "interest",
    where: DB, keep: "12 months. When an account is deleted its lines stay until then, without the person", who: "The administrators", sealed: "No",
    gone: "The nightly clean-up; deleting the account removes the person from the lines", tables: ["audit_log"],
  },
  {
    id: "deletions", what: "That an account was deleted: counts, times and the administrator", why: "To finish a deletion and to show it happened", basis: "legal", where: DB,
    keep: "No time limit; addresses and ids are cleared when it is done", who: "The administrators", sealed: "No", gone: "Not deleted", tables: ["account_deletions"],
  },
  {
    id: "health", what: "What a computer's own check found: fixed codes (for example 'background sync is not running') and since when. No text, names or addresses",
    why: "To tell you when foxsync on a computer does not work", basis: "contract", where: DB, keep: "The latest report only; goes with the computer", who: YOU_ADMIN, sealed: "No",
    gone: "With the removed computer, or deleting the account", tables: ["devices"],
  },
  {
    id: "diagnostics", what: "Diagnostics, only if you say yes: what failed or was slow, with versions, system, browser, counts and durations from fixed lists. No file names, addresses or texts",
    why: "To find and fix faults", basis: "consent", where: "A separate database (Cloudflare D1, EU)", keep: "Events 14 days (database recovery can bring deleted rows back for up to 30 days). Your answer: as long as the account",
    who: "The administrators", sealed: "No", gone: "Switching diagnostics off, the nightly clean-up, deleting the account",
    tables: ["diag:diag_choices", "diag:diag_events", "diag:diag_steps", "diag:diag_usage", "diag:diag_detail", "diag:diag_requests", "diag:diag_meta"],
  },
  {
    id: "server", what: "The server's own settings: mail account (password locked), who is responsible, release settings, random secrets. Holds the address of the administrator who changed a setting",
    why: "To run the server", basis: "interest", where: DB, keep: "Until changed or removed", who: "The administrators", sealed: "Partly",
    gone: "An administrator; deleting that account removes their address",
    tables: ["server_settings", "server_secrets", "mail_settings", "update_target", "gc_state", "d1_migrations"],
  },
];

/** Who else receives something. */
export const OUTSIDE: [string, string][] = [
  ["Cloudflare", "Runs the server: computing, database and file storage (the last two with EU jurisdiction), the sign-in in front of the website (Cloudflare Access, which sets its own cookie and keeps its own sign-in records) and the login list. It sees every request, with the IP address."],
  ["The mail server or smtp2go the administrator chose", "Only if the server sends mail. An invitation: the invited address, the inviting administrator's address, the website's address, the end date and the 'Who to ask' text. A code to delete one's own account: the person's address and the code."],
];

/** What stays on a person's own computer and in their browser. */
export const LOCAL: [string, string][] = [
  ["The foxsync program", "Its settings (server address, computer name, the folders of the linked profiles), your encryption keys (in the system's key store where there is one, otherwise in a file only you can read), a cache, backups of files it replaced, its log. Uninstalling removes them (it asks about the keys)."],
  ["Cookies", "foxsync sets none. Cloudflare Access sets a sign-in cookie for the website."],
  ["Browser storage", "Only what the pages need: which cards are open, choices not yet sent, a half-finished invitation file (in that tab only) and, on your own computer, the key of the local page. No tracking, no advertising, no outside scripts."],
];

/** `REQUEST_LOGS` in wrangler.toml says what is really on ("full" goes with [observability] there). */
export function requestLogText(setting: string | undefined): string {
  if (setting === "full")
    return "Request logs are on for this server: Cloudflare records each request with time, address path, IP address, program and version, coarse location and the answer, for at most 7 days. Contents are not recorded and query strings are removed; Cloudflare says it also hides the values of cookie and sign-in headers. These logs are not tied to the EU. Only whoever holds the operator's Cloudflare account can read them.";
  if (setting === "off") return "Request logs are off for this server.";
  return "This server does not say whether it keeps request logs. Ask who is responsible for it.";
}

export interface Controller {
  name: string;
  contact: string;
  address: string;
  country: string;
}

const cell = (s: string) => s.replaceAll("|", "\\|");
/** The table as docs/PRIVACY.md carries it. */
export function markdownTable(): string {
  const head = "| What | What for | Legal basis | Where | How long | Who can see it | Unreadable to the server | Deleted by |\n|---|---|---|---|---|---|---|---|\n";
  return head + ROWS.map((r) => `| ${[r.what, r.why, BASIS[r.basis], r.where, r.keep, r.who, r.sealed, r.gone].map(cell).join(" | ")} |`).join("\n") + "\n";
}
