// Privacy (design section 113): the public page, who is responsible, "I have read it", and a person's own data as a file.
import { asAdmin } from "./admins";
import type { Actor } from "./auth";
import { diagDB } from "./diag/store";
import { mailReady } from "./inviteMail";
import { BASIS, LOCAL, OUTSIDE, PRIVACY_VERSION, ROWS, requestLogText, type Controller } from "./privacyData";
import { auditStmt, bad, json, readJson } from "./util";

const FIELDS = ["name", "contact", "address", "country"] as const;
const MAX: Record<keyof Controller, number> = { name: 120, contact: 200, address: 300, country: 80 };

export async function controller(env: Env): Promise<Controller> {
  const { results } = await env.DB.prepare("SELECT key, value FROM server_settings WHERE key IN ('privacy_name', 'privacy_contact', 'privacy_address', 'privacy_country')").all<{ key: string; value: string }>();
  const v = new Map(results.map((r) => [r.key, r.value]));
  return Object.fromEntries(FIELDS.map((f) => [f, v.get("privacy_" + f) ?? ""])) as unknown as Controller;
}
/** Enough to say who to turn to: a name and a way to reach them. */
const isSet = (c: Controller) => !!c.name && !!c.contact;

export async function getController(env: Env): Promise<Response> {
  const c = await controller(env);
  return json({ ...c, set: isSet(c) });
}

export async function putController(req: Request, env: Env, actor: Actor): Promise<Response> {
  const body = await readJson(req);
  const now = Date.now();
  const stmts: D1PreparedStatement[] = [];
  for (const f of FIELDS) {
    const raw = body[f] ?? "";
    // eslint-disable-next-line no-control-regex
    if (typeof raw !== "string" || raw.trim().length > MAX[f] || /[\u0000-\u0009\u000b-\u001f\u007f]/.test(raw)) bad("invalid_" + f);
    const v = raw.trim();
    stmts.push(
      v
        ? env.DB.prepare("INSERT INTO server_settings (key, value, updated_at, updated_by) VALUES (?1, ?2, ?3, ?4) ON CONFLICT(key) DO UPDATE SET value = ?2, updated_at = ?3, updated_by = ?4").bind("privacy_" + f, v, now, actor.label)
        : env.DB.prepare("DELETE FROM server_settings WHERE key = ?1").bind("privacy_" + f),
    );
  }
  await asAdmin(env, actor, [...stmts, auditStmt(env, actor.label, "privacy.set", null)]);
  return getController(env);
}

/** Has this account confirmed reading the current notice? Never consent, and nothing waits for it. */
export async function seenState(env: Env, accountId: string, origin: string): Promise<Response> {
  const r = await env.DB.prepare("SELECT privacy_version AS v, privacy_at AS at FROM accounts WHERE id = ?1").bind(accountId).first<{ v: number | null; at: number | null }>();
  return json({ version: PRIVACY_VERSION, seen: r?.v ?? null, seen_at: r?.at ?? null, url: origin + "/privacy" });
}

export async function markSeen(req: Request, env: Env, accountId: string, origin: string): Promise<Response> {
  const body = await readJson(req);
  // the version the person was shown: an older one, sent by a page left open, does not count for the new text
  if (body.version !== PRIVACY_VERSION) bad("privacy_version_old", 409);
  await env.DB.prepare("UPDATE accounts SET privacy_version = ?1, privacy_at = ?2 WHERE id = ?3 AND (privacy_version IS NOT ?1)").bind(PRIVACY_VERSION, Date.now(), accountId).run();
  return seenState(env, accountId, origin);
}

// ---- the page ----

const esc = (s: string) => s.replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`);
const lines = (s: string) => esc(s).replaceAll("\n", "<br>");

const STYLE = `
:root{color-scheme:light dark;--line:#d8d8d8;--soft:#666}
@media (prefers-color-scheme:dark){:root{--line:#444;--soft:#aaa}}
body{font:16px/1.55 system-ui,sans-serif;max-width:52rem;margin:0 auto;padding:1.2rem}
h1{font-size:1.6rem;line-height:1.25}h2{font-size:1.2rem;margin-top:2rem}
.who{border:1px solid var(--line);border-radius:8px;padding:.6rem 1rem}
article{border-top:1px solid var(--line);padding:.7rem 0;break-inside:avoid}
article h3{font-size:1rem;margin:0 0 .4rem}
dl{display:grid;grid-template-columns:11rem 1fr;gap:.15rem 1rem;margin:0}
dt{color:var(--soft)}dd{margin:0}
@media (max-width:34rem){dl{grid-template-columns:1fr}dd{margin:0 0 .4rem}}
@media print{body{max-width:none;font-size:11pt;padding:0}}
`;

export const PAGE_CSP = "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'";

export async function page(env: Env): Promise<Response> {
  const c = await controller(env);
  const self = (await env.DB.prepare("SELECT value FROM server_settings WHERE key = 'self_delete'").first<{ value: string }>())?.value === "1" && (await mailReady(env));
  const erase = self
    ? "and delete your account and its data yourself (Settings on the website, \"Your data\"; a code is mailed to you to confirm it), or ask the contact above or an administrator to do it"
    : "and have your account and its data deleted: ask the contact above or an administrator";
  const who = isSet(c)
    ? `<p><strong>${esc(c.name)}</strong>${c.address ? "<br>" + lines(c.address) : ""}${c.country ? "<br>" + esc(c.country) : ""}<br>Contact: ${esc(c.contact)}</p>`
    : "<p><strong>Not filled in yet.</strong> The administrator of this server has not said who is responsible for it. Ask whoever gave you access.</p>";
  const rows = ROWS.map(
    (r) =>
      `<article id="${r.id}"><h3>${esc(r.what)}</h3><dl>` +
      [["What for", r.why], ["Legal basis", BASIS[r.basis]], ["Where", r.where], ["How long", r.keep], ["Who can see it", r.who], ["Unreadable to the server", r.sealed], ["Deleted by", r.gone]]
        .map(([k, v]) => `<dt>${k}</dt><dd>${esc(v!)}</dd>`)
        .join("") +
      "</dl></article>",
  ).join("\n");
  const pairs = (l: [string, string][]) => l.map(([k, v]) => `<p><strong>${esc(k)}.</strong> ${esc(v)}</p>`).join("");
  const html = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Privacy - foxsync</title><style>${STYLE}</style></head><body>
<h1>Privacy on this foxsync server</h1>
<p>Version ${PRIVACY_VERSION} of this notice.</p>
<p>foxsync keeps your browsers in step between your computers. What you sync is <strong>encrypted on your computers</strong>; the server cannot read it. It does see some things about you and your computers: this page lists all of them.</p>
<div class="who"><h2 style="margin-top:.4rem">Who is responsible</h2>${who}</div>
<h2>Your rights</h2>
<p>You can see and download what the server holds about you (Settings, "Your data", or <code>foxsync export</code>), have wrong things corrected, ${erase}. You can object to what rests on a legitimate interest, ask for a limit on its use, and take back a consent at any time without anything else changing. You can also complain to the data protection authority where you live.</p>
<p>Diagnostics is the only optional collection. It is off until you say yes, and you switch it off in the same place (Settings, or <code>foxsync diagnostics off</code>).</p>
<h2>Server logs</h2>
<p>${esc(requestLogText(env.REQUEST_LOGS))}</p>
<h2>What is stored</h2>
${rows}
<h2>Who else receives something</h2>
${pairs(OUTSIDE)}
<p>These companies may process data outside your country, also outside the EU, under their own terms.</p>
<h2>On your computer and in your browser</h2>
${pairs(LOCAL)}
</body></html>
`;
  return new Response(html, { headers: { "content-type": "text/html; charset=utf-8", "cache-control": "no-cache" } });
}

// ---- a person's own data ----

const MAX_ROWS = 20_000;
/** Anything that reads as an email address. */
const ADDRESS = /[^\s"'\\<>(),;:\[\]{}]+@(?:[^\s"'\\<>(),;:\[\]{}@.]+(?:\.[^\s"'\\<>(),;:\[\]{}@.]+)+|localhost)/g;

/**
 * Everything the server holds about one account, as a readable file. Other people's addresses are left out; login
 * tokens, hardware and IP fingerprints are secrets or one-way values and are only counted or named.
 */
export async function exportData(env: Env, accountId: string): Promise<Response> {
  const all = async (sql: string, ...bind: unknown[]) => (await env.DB.prepare(`${sql} LIMIT ${MAX_ROWS}`).bind(...(bind.length ? bind : [accountId])).all<Record<string, unknown>>()).results;
  const mails = "(SELECT email FROM identities WHERE account_id = ?1)";
  const computers = "(SELECT id FROM devices WHERE account_id = ?1)";
  const profiles = "(SELECT id FROM profiles WHERE account_id = ?1)";
  const own = await all(`SELECT email FROM identities WHERE account_id = ?1`);
  const mine = new Set(own.map((r) => r.email as string));
  // earlier addresses and removed computers noted on the account are the person's too (design section 117)
  for (const r of await all("SELECT j.value AS email FROM accounts a, json_each(a.former_addresses) j WHERE a.id = ?1")) mine.add(r.email as string);
  const mineLower = new Set([...mine].map((m) => m.toLowerCase()));
  /** does a log line's detail name somebody else: an address, or an id (26 characters) that is not one's own? */
  const othersIn = (detail: unknown) =>
    typeof detail === "string" && ((detail.match(/[0-9A-HJKMNP-TV-Z]{26}/g) ?? []).some((id) => !ownThings.has(id)) || (detail.match(ADDRESS) ?? []).some((a) => !mineLower.has(a.toLowerCase())));
  const data: Record<string, unknown> = {
    account: await all("SELECT * FROM accounts WHERE id = ?1"),
    sign_ins: await all("SELECT email, sub, created_at, last_login_at FROM identities WHERE account_id = ?1"),
    administrator: (await all(`SELECT email, added_at FROM admins WHERE email IN ${mails}`)),
    account_requests: await all(`SELECT email, status, created_at, decided_at FROM signup_requests WHERE email IN ${mails}`),
    invitations: (await all(`SELECT email, alias, name, created_at, expires_at, withdrawn_at, used_at, mail_state, sent_at, mail_error FROM invites WHERE account_id = ?1 OR email IN ${mails} OR alias IN ${mails}`)),
    computers: await all("SELECT id, name, pubkey, created_at, last_seen_at, last_sync_at, revoked_at, agent_version, agent_version_at, agent_os, health, health_at, hardware_state FROM devices WHERE account_id = ?1"),
    hardware_fingerprints: await all(`SELECT device_id, part, kind, seen_at FROM device_hardware WHERE device_id IN ${computers}`),
    hardware_blocks: await all(`SELECT device_id, reason, blocked_at FROM hardware_blocks WHERE account_id = ?1`),
    refused_computers: await all("SELECT at, name, allowed_at FROM hardware_refusals WHERE account_id = ?1"),
    pairing_requests: await all(`SELECT name, status, created_at, expires_at, country FROM enrollments WHERE account_id = ?1 OR device_id IN ${computers}`),
    profiles: await all("SELECT id, name, family, created_at, deleted_at, key_id FROM profiles WHERE account_id = ?1"),
    versions: await all(`SELECT id, profile_id, layer, device_id, created_at, size FROM snapshots WHERE profile_id IN ${profiles}`),
    removed_profiles: await all("SELECT id, deleted_at, removed_at FROM removed_profiles WHERE account_id = ?1"),
    reported_by_computers: await all(`SELECT * FROM device_variants WHERE device_id IN ${computers}`),
    stored_files: await all("SELECT COUNT(*) AS number, COALESCE(SUM(b.size), 0) AS bytes FROM blob_owners o JOIN blobs b ON b.id = o.blob_id WHERE o.account_id = ?1"),
    keys: await all("SELECT key_id, created_at, created_by_device FROM account_keys WHERE account_id = ?1"),
    locked_keys: await all(`SELECT device_id, key_id, wrapped FROM device_keys WHERE device_id IN ${computers}`),
    storage_history: await all("SELECT day, used_bytes, snapshot_count FROM usage_daily WHERE account_id = ?1"),
    problem_reports: await all("SELECT number, at, device_name, version, done_at, body FROM problem_reports WHERE account_id = ?1"),
    usage_counters: await all("SELECT * FROM usage_counters WHERE account_id = ?1"),
    saves_per_day: await all("SELECT day, n FROM commit_counts WHERE account_id = ?1"),
    backup_rules: await all("SELECT keep_last, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly, updated_at FROM account_retention WHERE account_id = ?1"),
    backup_groups: await all(`SELECT g.name, m.profile_id FROM backup_group_profiles m JOIN backup_groups g ON g.id = m.group_id WHERE m.profile_id IN ${profiles}`),
  };
  // the log. A line is written out in full only when the person did it to something of their own: what they did as an
  // administrator concerns other people, and what others did concerns those others too.
  const log = await all(
    `SELECT at, actor_email, action, target, detail FROM audit_log
      WHERE actor_email IN ${mails} OR target = ?1 OR target IN ${mails} OR target IN ${computers} OR target IN ${profiles}
         OR actor_email IN (SELECT 'device:' || id FROM devices WHERE account_id = ?1)
         OR actor_email IN (SELECT 'device:' || email FROM identities WHERE account_id = ?1)
         OR target IN (SELECT j.value FROM accounts a, json_each(a.former_computers) j WHERE a.id = ?1)
         OR actor_email IN (SELECT 'device:' || j.value FROM accounts a, json_each(a.former_computers) j WHERE a.id = ?1)
      ORDER BY at`,
  );
  const ownThings = new Set<unknown>([accountId, ...mine]);
  for (const r of await all("SELECT id FROM devices WHERE account_id = ?1")) ownThings.add(r.id);
  for (const r of await all("SELECT j.value AS id FROM accounts a, json_each(a.former_computers) j WHERE a.id = ?1")) ownThings.add(r.id);
  for (const r of await all("SELECT id FROM profiles WHERE account_id = ?1")) ownThings.add(r.id);
  const ownActors = new Set<unknown>([...mine, ...[...ownThings].map((t) => "device:" + String(t))]);
  data.log = log.map((l) => {
    const me = ownActors.has(l.actor_email);
    if (me && (l.target === null || ownThings.has(l.target)) && !othersIn(l.detail)) return l;
    return { at: l.at, action: l.action, by: me ? "you" : "an administrator or the server" };
  });
  const diag = await diagDB(env);
  if (diag) {
    const d = async (sql: string) => (await diag.prepare(`${sql} LIMIT ${MAX_ROWS}`).bind(accountId).all()).results;
    data.diagnostics = {
      answer: await d("SELECT answer, at FROM diag_choices WHERE account_id = ?1"),
      events: await d("SELECT * FROM diag_events WHERE account_id = ?1"),
      steps: await d("SELECT * FROM diag_steps WHERE account_id = ?1"),
    };
  }
  const out = {
    what: "Everything this foxsync server holds about your account. Times are milliseconds since 1970.",
    not_in_here: [
      "What you sync. It is encrypted and the server cannot read it: get it back with foxsync itself (restore), which decrypts it on your computer.",
      "Login tokens and the fingerprints of hardware and IP addresses: secrets or one-way values that say nothing by themselves.",
      "Request logs, if the server has them: Cloudflare holds them for at most 7 days; ask who is responsible.",
      "Other people's addresses.",
    ],
    made_at: new Date().toISOString(),
    cut_at: MAX_ROWS,
    ...data,
  };
  // one last pass over everything, free text included (a reason an administrator wrote, what a mail server answered)
  const text = JSON.stringify(out, (_, v: unknown) => (typeof v === "string" ? v.replace(ADDRESS, (a) => (mineLower.has(a.toLowerCase()) ? a : "(another address)")) : v), 2);
  return new Response(text + "\n", {
    headers: { "content-type": "application/json", "content-disposition": 'attachment; filename="foxsync-my-data.json"', "cache-control": "no-store" },
  });
}
