// Invitations (DESIGN section 100): an administrator names addresses, each gets its account at its first sign-in,
// without a second approval. An invitation gives an account to the verified address only, once, before it expires, and
// never administrator rights.
import { LIST_MAX, releaseClosed, runList, nightlyCompare } from "./accessList";
import { formerLists, listSetup, listWanted } from "./listConnection";
import { hasSettingsKey, keyId } from "./secretbox";
import { asAdmin } from "./admins";
import type { Actor } from "./auth";
import { inviteOrigin, mailReady, queueStopped, rememberOrigin, runInviteMail } from "./inviteMail";
import { adminAddresses, inviteAddress, openSql, readState } from "./inviteState";
import { mailRow } from "./mail";
import { RELEASE_HOLD } from "./mailQueue";
import { cursorValues, foldSql, pageOf, parsePage, searchWords } from "./paging";
import { approveSignup } from "./signups";
import { HttpError, auditStmt, bad, guard, guardedBatch, json, normalizeEmail, readJson, ulid } from "./util";

export const VALID_MS = 30 * 24 * 3600_000;
const KEEP_CLOSED_MS = 90 * 24 * 3600_000;
export const RESEND_PAUSE_MS = 3600_000;
export const MAX_PER_CREATE = 100;
export const MAX_PER_CHECK = 500;

type InviteRow = {
  email: string;
  alias: string | null;
  name: string | null;
  created_at: number;
  created_by: string;
  expires_at: number;
  withdrawn_at: number | null;
  used_at: number | null;
  mail_state: string;
  sent_at: number | null;
  claimed_at: number | null;
  mail_error: string | null;
  list_state: string;
  list_refused: string | null;
  list_added_by_us: number;
  alias_added_by_us: number;
  state: string;
};

const stateSql = (now: number) =>
  `CASE WHEN used_at IS NOT NULL THEN 'used' WHEN withdrawn_at IS NOT NULL THEN 'withdrawn' WHEN expires_at <= ?${now} THEN 'expired'
        WHEN mail_state IN ('queued','sending') THEN 'waiting' WHEN mail_state = 'failed' THEN 'failed' WHEN mail_state = 'sent' THEN 'sent'
        ELSE 'no_mail' END`;
export const STATES = ["waiting", "sent", "no_mail", "failed", "used", "withdrawn", "expired"];

/**
 * An open invitation whose addresses all got an account another way is used up. When only one of two did, that one is
 * dropped and the invitation stays open for the other.
 */
async function markUsed(env: Env): Promise<void> {
  const now = Date.now();
  const has = (col: string) => `EXISTS (SELECT 1 FROM identities WHERE email = invites.${col})`;
  await env.DB.batch([
    env.DB.prepare(
      `UPDATE invites SET used_at = ?1, account_id = i.account_id, mail_state = CASE WHEN mail_state IN ('queued','sending') THEN 'none' ELSE mail_state END
       FROM identities i WHERE (i.email = invites.email OR i.email = invites.alias) AND ${openSql(1)}
         AND (invites.alias IS NULL OR (${has("email")} AND ${has("alias")}))`,
    ).bind(now),
    // whether foxsync put the dropped address on the login list stays noted in access_list_ours
    env.DB.prepare(
      `UPDATE OR IGNORE invites SET email = alias, alias = NULL, list_added_by_us = alias_added_by_us, alias_added_by_us = 0
       WHERE alias IS NOT NULL AND ${has("email")} AND ${openSql(1)}`,
    ).bind(now),
    env.DB.prepare(`UPDATE invites SET alias = NULL, alias_added_by_us = 0 WHERE alias IS NOT NULL AND ${has("alias")} AND ${openSql(1)}`).bind(now),
  ]);
}

/** GET .../invites?q=&state=&limit=&cursor=, newest first. */
export async function listInvites(env: Env, url: URL): Promise<Response> {
  await markUsed(env);
  const st = url.searchParams.get("state") ?? "all";
  // "unmailed": every open one that has not got the mail, whatever the reason
  if (st !== "all" && st !== "unmailed" && !STATES.includes(st)) bad("invalid_state");
  const page = parsePage(url, { max: 200, dflt: 50 });
  const binds: unknown[] = [Date.now()];
  const bind = (v: unknown) => `?${binds.push(v)}`;
  const where = st === "all" ? ["?1 > 0"] : ["?1 > 0", st === "unmailed" ? `${stateSql(1)} IN ('waiting', 'no_mail', 'failed')` : `${stateSql(1)} = ${bind(st)}`];
  for (const w of searchWords(page.q)) {
    const p = bind(w);
    where.push(`instr(${foldSql("email || char(10) || coalesce(alias, '') || char(10) || coalesce(name, '')")}, ${p}) > 0`);
  }
  const sql = () => `WHERE ${where.join(" AND ")}`;
  const count = env.DB.prepare(`SELECT COUNT(*) AS n FROM invites ${sql()}`).bind(...binds);
  if (page.cursor) {
    const [at, email] = cursorValues(page.cursor, ["number", "string"]);
    where.push(`(created_at, email) < (${bind(at)}, ${bind(email)})`);
  }
  const list = env.DB.prepare(`SELECT *, ${stateSql(1)} AS state FROM invites ${sql()} ORDER BY created_at DESC, email DESC LIMIT ${bind(page.limit + 1)}`).bind(...binds);
  const [total, rows, sums] = await env.DB.batch([
    count,
    list,
    env.DB.prepare(
      `SELECT COALESCE(SUM(mail_state IN ('queued','sending') AND ${openSql(1)}), 0) AS waiting,
              COALESCE(SUM(mail_state = 'failed' AND ${openSql(1)}), 0) AS failed,
              COALESCE(SUM(list_state = 'pending' AND withdrawn_at IS NULL), 0) + (SELECT COUNT(*) FROM access_list_additions WHERE refused = 0) AS list_pending,
              COALESCE(SUM(${againSql(1)}), 0) AS failed_again,
              COALESCE(SUM(mail_state = 'sent' AND ${openSql(1)}), 0) AS open_sent,
              COALESCE(SUM(${openSql(1)}), 0) AS open,
              (SELECT COUNT(*) FROM access_list_removals WHERE refused = 0) AS removals
         FROM invites`,
    ).bind(Date.now()),
  ]);
  const out = pageOf(rows!.results as InviteRow[], page.limit, (r) => [r.created_at, r.email]);
  const n = sums!.results[0] as { waiting: number; failed: number; failed_again: number; list_pending: number; removals: number; open_sent: number; open: number };
  const s = await readState(env);
  const { cfg, locked, row: link } = await listSetup(env);
  const set = cfg !== null;
  const server = await mailRow(env);
  return json({
    invites: out.rows.map((r) => ({
      email: r.email,
      alias: r.alias,
      name: r.name,
      state: r.state,
      created_at: r.created_at,
      created_by: r.created_by,
      expires_at: r.expires_at,
      sent_at: r.sent_at,
      mail_error: r.mail_error,
      list_pending: set && r.list_state === "pending",
      list_refused: set ? r.list_refused : null,
    })),
    next_cursor: out.next_cursor,
    total: (total!.results[0] as { n: number }).n,
    mail_ready: await mailReady(env),
    mail_method: server?.method ?? "smtp",
    /** what the last test mail of these settings said */
    mail_test: server?.last_test_at == null ? "never" : server.last_test_error === null ? "ok" : "failed",
    mail_stopped: await queueStopped(env),
    waiting: n.waiting,
    failed: n.failed,
    /** the open invitations by whether the mail got out */
    mail_counts: { sent: n.open_sent, failed: n.failed, unsent: n.open - n.open_sent - n.failed },
    /** how many of the failed ones "send all failed again" takes */
    failed_again: n.failed_again,
    mail_held: server && (server.hold_until ?? 0) > Date.now() ? { error: server.hold_error, until: server.hold_until } : null,
    list: {
      configured: set,
      used: set ? s.list_used : null,
      max: LIST_MAX,
      missing: set ? s.list_missing : null,
      pending: set ? n.list_pending : 0,
      removals: n.removals,
      refused_removals: set
        ? (await env.DB.prepare("SELECT email FROM access_list_removals WHERE refused = 1 ORDER BY email LIMIT 20").all<{ email: string }>()).results.map((r) => r.email)
        : [],
      last_error: set ? s.list_error : null,
      checked_at: set ? s.list_checked_at : null,
      /** where the connection comes from; the Worker secrets win over the page */
      source: cfg?.source ?? (locked === "secrets_invalid" ? "secrets" : link.token_box ? "page" : null),
      name: cfg ? cfg.name : link.list_name,
      token_expires_at: cfg?.source === "page" ? link.token_expires_at : null,
      locked,
      settings_key: await settingsKeyState(env),
      former: await formerLists(env),
      refused_additions: set
        ? (await env.DB.prepare("SELECT email FROM access_list_additions WHERE refused = 1 ORDER BY email LIMIT 20").all<{ email: string }>()).results.map((r) => r.email)
        : [],
    },
  });
}

async function settingsKeyState(env: Env): Promise<"ok" | "no_settings_key" | "invalid_settings_key"> {
  if (!hasSettingsKey(env)) return "no_settings_key";
  try {
    await keyId(env, "cflist");
    return "ok";
  } catch (e) {
    if (!(e instanceof HttpError)) throw e;
    return "invalid_settings_key";
  }
}

/** What each of the addresses is to this server: all of them in three reads. */
async function statusOf(env: Env, emails: string[]): Promise<Map<string, "new" | "account" | "signup_pending" | "signup_denied" | "invited">> {
  const list = JSON.stringify(emails);
  const [accounts, invited, asked] = await env.DB.batch<{ email: string; status?: string }>([
    env.DB.prepare("SELECT email FROM identities WHERE email IN (SELECT value FROM json_each(?1))").bind(list),
    env.DB.prepare(
      `SELECT email FROM invites WHERE ${openSql(2)} AND email IN (SELECT value FROM json_each(?1))
       UNION SELECT alias FROM invites WHERE ${openSql(2)} AND alias IN (SELECT value FROM json_each(?1))`,
    ).bind(list, Date.now()),
    env.DB.prepare("SELECT email, status FROM signup_requests WHERE status IN ('pending', 'denied') AND email IN (SELECT value FROM json_each(?1))").bind(list),
  ]);
  const out = new Map<string, "new" | "account" | "signup_pending" | "signup_denied" | "invited">(emails.map((e) => [e, "new"]));
  for (const r of asked!.results) out.set(r.email, r.status === "pending" ? "signup_pending" : "signup_denied");
  for (const r of invited!.results) out.set(r.email, "invited");
  for (const r of accounts!.results) out.set(r.email, "account");
  return out;
}

/** POST .../invites/check {emails}: for the preview of a file. Stores nothing. */
export async function checkInvites(req: Request, env: Env): Promise<Response> {
  const body = await readJson(req);
  if (!Array.isArray(body.emails) || body.emails.length > MAX_PER_CHECK) bad("invalid_emails");
  const asked = body.emails as unknown[];
  const known = new Map<string, string>();
  for (const raw of asked) {
    if (typeof raw !== "string" || raw.length > 320) bad("invalid_emails");
    const e = inviteAddress(raw);
    if (e) known.set(raw, e);
  }
  const status = await statusOf(env, [...new Set(known.values())]);
  return json(Object.fromEntries((asked as string[]).map((raw) => [raw, known.has(raw) ? status.get(known.get(raw)!)! : "invalid"])));
}

interface Person {
  email: string;
  alias: string | null;
  name: string | null;
  /** the administrator said: invite although a request from the address was refused */
  anyway: boolean;
}
export type Result = "added" | "approved" | "exists" | "has_account" | "conflict" | "denied" | "invalid";
export interface Outcome {
  email: string;
  result: Result;
  /** conflict, exists, has_account: the address of the other one */
  with?: string;
  /** conflict, has_account: the name of the account */
  account?: string;
  /** denied: the address whose request was refused */
  denied?: string;
  /** added: the mail waits until then, as one went to the address less than an hour ago */
  mail_after?: number;
}

/** A name cut to 64 as the server counts it (UTF-16), never through a character. */
function cleanName(v: unknown): string | null {
  if (typeof v !== "string") return null;
  const s = v.replace(/[\u0000-\u001f\u007f-\u009f\u202a-\u202e\u2066-\u2069]+/g, " ").trim();
  let out = "";
  for (const c of s) {
    if (out.length + c.length > 64) break;
    out += c;
  }
  return out.trim() || null;
}

interface Who {
  addresses: string[];
  name: string | null;
}
/**
 * Whether two entries that share an address are plainly the same person: the same addresses, or all of one among the
 * other's, and no names that say otherwise. Anything else is not acted on, or two people end up in one account.
 * ui/src/csv.ts has the same rule for the rows of a file.
 */
function samePerson(p: Who, other: Who, kind: "row" | "invite" | "account"): boolean {
  const fold = (n: string | null) => (n ?? "").toLowerCase().replace(/\s+/g, " ").trim();
  const [a, b] = [fold(p.name), fold(other.name)];
  const differ = a !== "" && b !== "" && a !== b;
  const alike = a !== "" && a === b;
  const within = p.addresses.every((e) => other.addresses.includes(e));
  const covers = other.addresses.every((e) => p.addresses.includes(e));
  // exactly the addresses of an account: that is who signs in with them, whatever the account is called
  if (within && covers) return kind === "account" || !differ;
  if (within) return kind === "row" ? alike : !differ;
  return covers && alike;
}

/**
 * Approving a sign-up request that is already waiting is what approving always does (signups.ts): a new account named as
 * in the invitation.
 */
async function approveWaiting(env: Env, actor: Actor, email: string, name: string | null): Promise<string> {
  const req = new Request("https://approve.invalid/", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ name: name ?? email.split("@")[0]!.slice(0, 64) }),
  });
  const res = await approveSignup(req, env, actor, email);
  return ((await res.json()) as { account_id: string }).account_id;
}

type Found = Who & { first: string };
/** The accounts that have any of the addresses, each with all of its addresses. */
async function accountsWith(env: Env, list: string): Promise<Found[]> {
  const { results } = await env.DB.prepare(
    `SELECT i.email, i.account_id, a.name FROM identities i JOIN accounts a ON a.id = i.account_id
      WHERE i.account_id IN (SELECT account_id FROM identities WHERE email IN (SELECT value FROM json_each(?1)))
      ORDER BY i.created_at, i.email`,
  )
    .bind(list)
    .all<{ email: string; account_id: string; name: string }>();
  const out = new Map<string, Found>();
  for (const r of results) {
    const a = out.get(r.account_id);
    if (a) a.addresses.push(r.email);
    else out.set(r.account_id, { addresses: [r.email], name: r.name, first: r.email });
  }
  return [...out.values()];
}

/**
 * POST .../invites {people: [{email, alias?, name?, invite_refused?}], send_mail, dry_run?}. One result per person;
 * repeating a call changes nothing. `dry_run`: only says what would happen (the preview of a file, 500 people).
 */
export async function createInvites(req: Request, env: Env, actor: Actor, url: URL): Promise<Response> {
  const origin = inviteOrigin(env, url);
  const body = await readJson(req);
  const dry = body.dry_run === true;
  if (!Array.isArray(body.people) || body.people.length < 1 || body.people.length > (dry ? MAX_PER_CHECK : MAX_PER_CREATE)) bad("invalid_people");
  if (typeof body.send_mail !== "boolean") bad("invalid_send_mail");
  await releaseClosed(env);
  await markUsed(env);

  const results: Outcome[] = [];
  const admins = await adminAddresses(env);
  type Entry = Person & Who & { at: number };
  const byAddress = new Map<string, Entry[]>();
  const entries: Entry[] = [];
  for (const raw of body.people as unknown[]) {
    const p = (raw ?? {}) as Record<string, unknown>;
    const given = typeof p.email === "string" ? p.email.slice(0, 320) : "";
    const email = inviteAddress(given);
    const second = typeof p.alias === "string" && p.alias.trim() !== "";
    let alias = second ? inviteAddress(p.alias as string) : null;
    const badAlias = second && alias === null;
    if (alias === email) alias = null;
    // two addresses of one account: an administrator's next to another would hand that other one their rights
    const adminPair = email !== null && alias !== null && (admins.has(email) || admins.has(alias));
    if (!email || badAlias || adminPair) {
      results.push({ email: given, result: "invalid" });
      continue;
    }
    const e: Entry = { email, alias, addresses: alias ? [email, alias] : [email], name: cleanName(p.name), anyway: p.invite_refused === true, at: results.length };
    results.push({ email, result: "added" });
    entries.push(e);
    for (const a of e.addresses) byAddress.set(a, [...(byAddress.get(a) ?? []), e]);
  }
  // two of this call with an address in common: one person named twice, or two of whom neither may be invited
  const out = (e: Entry) => results[e.at]!.result !== "added";
  for (const [address, sharing] of byAddress) {
    for (const [i, x] of sharing.entries()) {
      for (const y of sharing.slice(i + 1)) {
        if (!samePerson(y, x, "row") && !samePerson(x, y, "row")) {
          for (const [one, two] of [
            [x, y],
            [y, x],
          ] as const) {
            results[one.at] = { email: one.email, result: "conflict", with: two.email === one.email ? address : two.email };
          }
        } else if (!out(x) && !out(y)) {
          const drop = y.addresses.length > x.addresses.length ? x : y;
          results[drop.at] = { email: drop.email, result: "exists" };
        }
      }
    }
  }
  const people = entries.filter((e) => !out(e));

  const addresses = [...new Set(people.flatMap((p) => p.addresses))];
  const list = JSON.stringify(addresses);
  const status = await statusOf(env, addresses);
  const accounts = await accountsWith(env, list);
  const mail = body.send_mail && (await mailReady(env));
  const listed = await listWanted(env);
  const now = Date.now();
  const [old, removals] = await env.DB.batch<Record<string, unknown>>([
    env.DB.prepare("SELECT * FROM invites WHERE email IN (SELECT value FROM json_each(?1)) OR alias IN (SELECT value FROM json_each(?1))").bind(list),
    env.DB.prepare(
      `SELECT email FROM access_list_removals WHERE email IN (SELECT value FROM json_each(?1))
       UNION SELECT email FROM access_list_ours WHERE email IN (SELECT value FROM json_each(?1))`,
    ).bind(list),
  ]);
  const oldRows = old!.results as unknown as InviteRow[];
  const open = oldRows.filter((r) => r.used_at === null && r.withdrawn_at === null && r.expires_at > now);
  const invited: Found[] = open.map((r) => ({ addresses: r.alias ? [r.email, r.alias] : [r.email], name: r.name, first: r.email }));
  // addresses foxsync added to the list and has not taken off: they stay ours
  const ours = new Set((removals!.results as { email: string }[]).map((r) => r.email));
  for (const r of oldRows) {
    if (r.list_added_by_us) ours.add(r.email);
    if (r.alias_added_by_us && r.alias) ours.add(r.alias);
  }

  const rows: Record<string, unknown>[] = [];
  const replaced = new Set<string>();
  for (const p of people) {
    const shares = (f: Found) => p.addresses.some((e) => f.addresses.includes(e));
    const myAccounts = accounts.filter(shares);
    const myInvites = invited.filter(shares);
    const otherOf = (f: Found) => (p.addresses.includes(f.first) ? (f.addresses.find((e) => !p.addresses.includes(e)) ?? f.first) : f.first);
    const set = (r: Omit<Outcome, "email">) => (results[p.at] = { email: p.email, ...r });
    const account = myAccounts.find((f) => !samePerson(p, f, "account"));
    const invite = myInvites.find((f) => !samePerson(p, f, "invite"));
    if (account) set({ result: "conflict", with: otherOf(account), account: account.name ?? "" });
    else if (invite) set({ result: "conflict", with: otherOf(invite) });
    else if (myAccounts.length) set({ result: "has_account", with: myAccounts[0]!.first, account: myAccounts[0]!.name ?? "" });
    else if (myInvites.length) set({ result: "exists", with: myInvites[0]!.first });
    if (results[p.at]!.result !== "added") continue;
    const denied = p.addresses.find((e) => status.get(e) === "signup_denied");
    if (denied && !p.anyway) {
      set({ result: "denied", denied });
      continue;
    }
    const waiting = p.addresses.find((e) => status.get(e) === "signup_pending");
    if (dry) {
      if (waiting) set({ result: "approved" });
      continue;
    }
    let approved: string | null = null;
    if (waiting) {
      try {
        approved = await approveWaiting(env, actor, waiting, p.name);
      } catch (e) {
        if (!(e instanceof HttpError) || (e.code !== "identity_exists" && e.code !== "no_pending_signup")) throw e;
        if (e.code === "identity_exists") {
          set({ result: "has_account" });
          continue;
        }
        // decided meanwhile: an ordinary invitation
      }
    }
    if (approved) {
      const other = p.addresses.find((e) => e !== waiting);
      if (other) {
        await asAdmin(env, actor, [
          env.DB.prepare("INSERT OR IGNORE INTO identities (email, sub, account_id, created_at) VALUES (?1, NULL, ?2, ?3)").bind(other, approved, now),
          // the other address may have asked too: it has the account now
          env.DB.prepare("UPDATE signup_requests SET status = 'approved', decided_at = ?2, decided_by = ?3 WHERE email = ?1 AND status <> 'approved'").bind(other, now, actor.label),
        ]);
      }
      set({ result: "approved" });
    }
    for (const r of oldRows) if (p.addresses.includes(r.email) || (r.alias && p.addresses.includes(r.alias))) replaced.add(r.email);
    // a mail that went to the address keeps counting when its invitation is replaced
    const sentAt = Math.max(0, ...oldRows.filter((r) => r.email === p.email).map((r) => r.sent_at ?? 0)) || null;
    const queued = mail && !approved;
    const after = queued && sentAt !== null && sentAt + RESEND_PAUSE_MS > now ? sentAt + RESEND_PAUSE_MS : null;
    if (after !== null) results[p.at]!.mail_after = after;
    rows.push({
      email: p.email,
      alias: p.alias,
      name: p.name,
      account: approved,
      used: approved ? now : null,
      mail: queued ? "queued" : "none",
      sent: sentAt,
      next: after,
      list: listed ? "pending" : "off",
      a: ours.has(p.email) ? 1 : 0,
      b: p.alias && ours.has(p.alias) ? 1 : 0,
      id: ulid(now),
      detail: JSON.stringify({ ...(p.alias ? { alias: p.alias } : {}), mail: queued }),
    });
  }

  if (rows.length) {
    const data = JSON.stringify(rows);
    const col = (k: string) => `json_extract(value, '$.${k}')`;
    const kept = rows.flatMap((r) => [r.email, r.alias]).filter((e) => e !== null);
    // an old entry of ours under an address that is not invited again goes off the list
    const dropped = oldRows.filter((r) => replaced.has(r.email)).flatMap((r) => [r.list_added_by_us ? r.email : null, r.alias_added_by_us ? r.alias : null]).filter((e) => e !== null && !kept.includes(e));
    await asAdmin(env, actor, [
      env.DB.prepare("DELETE FROM invites WHERE email IN (SELECT value FROM json_each(?1))").bind(JSON.stringify([...replaced])),
      env.DB.prepare("INSERT OR IGNORE INTO access_list_removals (email, requested_at) SELECT value, ?2 FROM json_each(?1)").bind(JSON.stringify(dropped), now),
      env.DB.prepare(
        `INSERT INTO invites (email, alias, name, created_at, created_by, expires_at, used_at, account_id, mail_state, sent_at, mail_next_at, list_state, list_added_by_us, alias_added_by_us)
         SELECT ${col("email")}, ${col("alias")}, ${col("name")}, ?2, ?3, ?4, ${col("used")}, ${col("account")}, ${col("mail")}, ${col("sent")}, ${col("next")}, ${col("list")}, ${col("a")}, ${col("b")}
           FROM json_each(?1) WHERE true ON CONFLICT DO NOTHING`,
      ).bind(data, now, actor.label, now + VALID_MS),
      env.DB.prepare("DELETE FROM access_list_removals WHERE email IN (SELECT value FROM json_each(?1))").bind(JSON.stringify(kept)),
      env.DB.prepare(
        `INSERT INTO audit_log (id, at, actor_email, action, target, detail)
         SELECT ${col("id")}, ?2, ?3, 'invite.create', ${col("email")}, ${col("detail")} FROM json_each(?1)
          WHERE EXISTS (SELECT 1 FROM invites i WHERE i.email = ${col("email")} AND i.created_at = ?2 AND i.created_by = ?3)`,
      ).bind(data, now, actor.label),
      rememberOrigin(env, origin),
    ]);
  }
  return json({ results });
}

/** POST .../invites/run: one slice of the list and the mail, for the page that is open. */
export async function runSlice(env: Env): Promise<Response> {
  const until = Date.now() + 40_000;
  await markUsed(env);
  await runList(env, until, 1);
  const mail = await runInviteMail(env, Date.now() + 20_000);
  const n = await env.DB.prepare(
    "SELECT (SELECT COUNT(*) FROM invites WHERE list_state = 'pending' AND withdrawn_at IS NULL) + (SELECT COUNT(*) FROM access_list_additions WHERE refused = 0) AS pending, (SELECT COUNT(*) FROM access_list_removals WHERE refused = 0) AS removals",
  ).first<{ pending: number; removals: number }>();
  const s = await readState(env);
  const set = (await listSetup(env)).cfg !== null;
  return json({
    ...mail,
    list: { configured: set, pending: set ? n!.pending : 0, removals: set ? n!.removals : 0, error: set ? s.list_error : null,
      // more to do and no pause: at once, so that an open page does not wait a minute between slices
      next_at: set && n!.pending + n!.removals > 0 ? (s.list_next_at ?? Date.now()) : null },
  });
}

/** The background job (jobs.ts). The list comes first: no mail goes out to an address that is not on it yet. */
export async function runInviteJobs(env: Env, until: number): Promise<void> {
  await markUsed(env);
  await runList(env, until);
  await runInviteMail(env, until);
  await nightlyCompare(env);
  await env.DB.prepare("DELETE FROM invites WHERE used_at IS NULL AND (withdrawn_at < ?1 OR expires_at < ?1) AND list_added_by_us = 0 AND alias_added_by_us = 0")
    .bind(Date.now() - KEEP_CLOSED_MS)
    .run();
}

const find = async (env: Env, raw: string): Promise<InviteRow> => {
  const email = normalizeEmail(raw);
  const row = await env.DB.prepare(`SELECT *, ${stateSql(2)} AS state FROM invites WHERE email = ?1`).bind(email, Date.now()).first<InviteRow>();
  if (!row) throw new HttpError(404, "invite_not_found");
  return row;
};

/** POST .../invites/:email/resend: the mail once more, and 30 days from now. At most once an hour. */
export async function resendInvite(env: Env, actor: Actor, raw: string, url: URL): Promise<Response> {
  const origin = inviteOrigin(env, url);
  await markUsed(env);
  await releaseClosed(env);
  const row = await find(env, raw);
  if (row.state === "used") throw new HttpError(409, "invite_used");
  if (row.state === "withdrawn") throw new HttpError(409, "invite_withdrawn");
  if (!(await mailReady(env))) throw new HttpError(409, "mail_not_ready");
  if (row.state === "waiting") return json({ ok: true });
  const now = Date.now();
  if (row.sent_at !== null && now - row.sent_at < RESEND_PAUSE_MS) throw new HttpError(429, "resend_too_soon", { retry_after_ms: RESEND_PAUSE_MS - (now - row.sent_at) });
  const listed = await listWanted(env);
  const both = JSON.stringify([row.email, row.alias]);
  await asAdmin(env, actor, [
    env.DB.prepare(
      `UPDATE invites SET mail_state = 'queued', mail_tries = 0, mail_next_at = NULL, mail_error = NULL, claimed_at = NULL, expires_at = ?2,
         list_state = CASE WHEN list_state = 'done' THEN 'done' ELSE ?3 END,
         list_added_by_us = max(list_added_by_us, EXISTS (SELECT 1 FROM access_list_removals r WHERE r.email = invites.email)),
         alias_added_by_us = max(alias_added_by_us, EXISTS (SELECT 1 FROM access_list_removals r WHERE r.email = invites.alias))
       WHERE email = ?1 AND used_at IS NULL AND withdrawn_at IS NULL`,
    ).bind(row.email, now + VALID_MS, listed ? "pending" : "off"),
    env.DB.prepare("DELETE FROM access_list_removals WHERE email IN (SELECT value FROM json_each(?1))").bind(both),
    auditStmt(env, actor.label, "invite.resend", row.email),
    rememberOrigin(env, origin),
  ]);
  return json({ ok: true });
}

/** Failed mails that are worth another try: everything but an address the mail server refused for good. */
const againSql = (now: number) =>
  `mail_state = 'failed' AND coalesce(mail_error, '') NOT LIKE 'recipient_refused:5%' AND coalesce(mail_error, '') <> 'recipient_refused' AND ${openSql(now)}`;

/** POST .../invites/resend-failed: all of them at once, after whatever was wrong has been put right. */
export async function resendFailed(env: Env, actor: Actor, url: URL): Promise<Response> {
  const origin = inviteOrigin(env, url);
  await markUsed(env);
  await releaseClosed(env);
  if (!(await mailReady(env))) throw new HttpError(409, "mail_not_ready");
  const now = Date.now();
  const listed = await listWanted(env);
  const [r] = await asAdmin(env, actor, [
    env.DB.prepare(
      `UPDATE invites SET mail_state = 'queued', mail_tries = 0, mail_error = NULL, claimed_at = NULL, expires_at = ?2, list_refused = NULL,
         mail_next_at = CASE WHEN sent_at + ?4 > ?1 THEN sent_at + ?4 END,
         list_state = CASE WHEN list_state = 'done' THEN 'done' ELSE ?3 END
       WHERE ${againSql(1)}`,
    ).bind(now, now + VALID_MS, listed ? "pending" : "off", RESEND_PAUSE_MS),
    env.DB.prepare("UPDATE invite_state SET list_next_at = NULL, list_error = NULL WHERE id = 1"),
    env.DB.prepare("UPDATE mail_settings SET queue_error = NULL"),
    env.DB.prepare(RELEASE_HOLD),
    auditStmt(env, actor.label, "invite.retry", null),
    rememberOrigin(env, origin),
  ]);
  return json({ ok: true, queued: r!.meta.changes });
}

/** DELETE .../invites/:email: withdraw. */
export async function withdrawInvite(env: Env, actor: Actor, raw: string): Promise<Response> {
  await markUsed(env);
  const row = await find(env, raw);
  if (row.state === "used") throw new HttpError(409, "invite_used");
  if (row.state === "withdrawn") return json({ ok: true, changed: false });
  await asAdmin(env, actor, [
    env.DB.prepare(
      "UPDATE invites SET withdrawn_at = ?2, mail_state = CASE WHEN mail_state = 'queued' THEN 'none' ELSE mail_state END WHERE email = ?1 AND used_at IS NULL AND withdrawn_at IS NULL",
    ).bind(row.email, Date.now()),
    auditStmt(env, actor.label, "invite.withdraw", row.email),
  ]);
  await releaseClosed(env);
  return json({ ok: true, changed: true });
}

/** POST .../invites/retry: try the mail server and the login list again after they were held. */
export async function retryHeld(env: Env, actor: Actor): Promise<Response> {
  await asAdmin(env, actor, [
    env.DB.prepare("UPDATE invite_state SET list_next_at = NULL, list_error = NULL WHERE id = 1"),
    // what Cloudflare refused is tried once more
    env.DB.prepare(`UPDATE invites SET list_state = 'pending' WHERE list_state = 'failed' AND ${openSql(1)}`).bind(Date.now()),
    env.DB.prepare(
      `UPDATE invites SET mail_state = 'queued', mail_tries = 0, mail_next_at = NULL, mail_error = NULL, claimed_at = NULL
       WHERE mail_state = 'failed' AND mail_error = 'list_refused' AND ${openSql(1)}`,
    ).bind(Date.now()),
    env.DB.prepare("UPDATE access_list_removals SET refused = 0"),
    env.DB.prepare("UPDATE access_list_additions SET refused = 0"),
    env.DB.prepare("UPDATE mail_settings SET queue_error = NULL WHERE id = 1"),
    env.DB.prepare(RELEASE_HOLD),
    auditStmt(env, actor.label, "invite.retry", null),
  ]);
  return json({ ok: true });
}

/**
 * The first sign-in of an invited address (GET /app/api/session, only for an address without an account). True when an
 * account was made. Two sign-ins at the same moment make one account: the guard of the second one fails.
 */
export async function acceptInvite(env: Env, signedIn: string): Promise<boolean> {
  const now = Date.now();
  const inv = await env.DB.prepare(`SELECT email, alias, name FROM invites WHERE (email = ?1 OR alias = ?1) AND ${openSql(2)} ORDER BY email = ?1 DESC LIMIT 1`)
    .bind(signedIn, now)
    .first<{ email: string; alias: string | null; name: string | null }>();
  if (!inv) return false;
  const accountId = ulid(now);
  const other = signedIn === inv.email ? inv.alias : inv.email;
  // never an administrator's address next to somebody else's: their computers would act for the administrator
  const admins = await adminAddresses(env);
  const attach = other !== null && !admins.has(other) && !admins.has(signedIn) ? other : null;
  const name = inv.name ?? inv.email.split("@")[0]!.slice(0, 64);
  const identity = "INSERT OR IGNORE INTO identities (email, sub, account_id, created_at) VALUES (?1, NULL, ?2, ?3)";
  try {
    await guardedBatch(env, [
      guard(
        env,
        `EXISTS (SELECT 1 FROM invites WHERE email = ?1 AND ${openSql(2)}) AND NOT EXISTS (SELECT 1 FROM identities WHERE email IN (?3, ?4))`,
        inv.email,
        now,
        inv.email,
        inv.alias ?? inv.email,
      ),
      env.DB.prepare("INSERT INTO accounts (id, name, created_at) VALUES (?1, ?2, ?3)").bind(accountId, name, now),
      env.DB.prepare(identity).bind(signedIn, accountId, now),
      ...(attach ? [env.DB.prepare(identity).bind(attach, accountId, now)] : []),
      env.DB.prepare(
        "UPDATE invites SET used_at = ?2, account_id = ?3, mail_state = CASE WHEN mail_state IN ('queued','sending') THEN 'none' ELSE mail_state END WHERE email = ?1",
      ).bind(inv.email, now, accountId),
      env.DB.prepare("UPDATE signup_requests SET status = 'approved', decided_at = ?3, decided_by = 'invitation' WHERE email IN (?1, ?2) AND status <> 'approved'").bind(
        signedIn,
        attach ?? signedIn,
        now,
      ),
      auditStmt(env, signedIn, "invite.accept", inv.email, { account_id: accountId }),
    ]);
  } catch (e) {
    // somebody was faster (the other tab), or the invitation was withdrawn a moment ago
    if (e instanceof HttpError && e.code === "conflict_retry") return false;
    throw e;
  }
  return true;
}
