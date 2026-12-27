import { bootstrapAdmins, revokeDevice, type UserCtx } from "./auth";
import { beforeMerge as diagBeforeMerge, mergeAccounts as diagMerge } from "./diag/store";
import { DUE_AT_SQL } from "./purge";
import { recomputeAccountStmt } from "./quota";
import { MIN_LIMIT_BYTES } from "./retention";
import { loadDefaults } from "./retentionConfig";
import { HttpError, auditStmt, bad, guard, guardedBatch, json, normalizeEmail, parseUlid, readJson, ulid, validName } from "./util";

type Row = Record<string, unknown>;

async function accountExists(env: Env, id: string): Promise<boolean> {
  return (await env.DB.prepare("SELECT 1 AS x FROM accounts WHERE id = ?1").bind(id).first()) !== null;
}

function parseList(v: unknown): string[] {
  try {
    const x = JSON.parse(String(v ?? "[]"));
    return Array.isArray(x) ? x.filter((e) => e !== null) : [];
  } catch {
    return [];
  }
}

// ---- accounts ----

export async function listAccounts(env: Env): Promise<Response> {
  const { results } = await env.DB.prepare(
    `SELECT a.id AS id, a.name AS name, a.primary_key_id AS primary_key_id, a.disabled_at AS disabled_at, a.created_at AS created_at, a.quota_bytes AS quota_bytes, a.used_bytes AS used_bytes, a.update_channel AS update_channel,
            (SELECT json_group_array(i.email) FROM identities i WHERE i.account_id = a.id) AS identities,
            (SELECT COUNT(*) FROM devices d WHERE d.account_id = a.id AND d.revoked_at IS NULL) AS device_count,
            (SELECT COUNT(*) FROM profiles p WHERE p.account_id = a.id AND p.deleted_at IS NULL) AS profile_count,
            (SELECT COALESCE(SUM(b.size), 0) FROM blob_owners o JOIN blobs b ON b.id = o.blob_id WHERE o.account_id = a.id) AS bytes,
            (SELECT MAX(d.last_seen_at) FROM devices d WHERE d.account_id = a.id) AS last_seen_at
       FROM accounts a ORDER BY a.created_at, a.id LIMIT 500`,
  ).all<Row>();
  return json({ accounts: results.map((r) => ({ ...r, identities: parseList(r.identities) })) });
}

/** Metadata of one account (names, sizes, last-seen). Never contents. */
export async function getAccount(env: Env, id: string): Promise<Response> {
  parseUlid(id);
  const acc = await env.DB.prepare("SELECT id, name, primary_key_id, disabled_at, created_at, quota_bytes, used_bytes, update_channel FROM accounts WHERE id = ?1").bind(id).first<Row>();
  if (!acc) throw new HttpError(404, "account_not_found");
  const [ids, devs, profs, keys] = await env.DB.batch([
    env.DB.prepare("SELECT email, created_at, last_login_at FROM identities WHERE account_id = ?1 ORDER BY created_at").bind(id),
    env.DB.prepare(
      "SELECT id, name, created_at, last_seen_at, revoked_at FROM devices WHERE account_id = ?1 ORDER BY created_at DESC LIMIT 500",
    ).bind(id),
    env.DB.prepare(`SELECT id, name, key_id, created_at, deleted_at, ${DUE_AT_SQL} AS remove_at FROM profiles WHERE account_id = ?1 ORDER BY created_at LIMIT 1000`).bind(id),
    env.DB.prepare("SELECT key_id, created_at, verifier_source FROM account_keys WHERE account_id = ?1 ORDER BY key_id").bind(id),
  ]);
  return json({ ...acc, quota_default_bytes: (await loadDefaults(env)).limit_bytes, identities: ids?.results, devices: devs?.results, profiles: profs?.results, keys: keys?.results });
}

/** PUT /app/api/admin/accounts/:id/update-channel {channel: main | beta | null}: the per-account override for testing (null = follow the server). */
export async function setAccountChannel(req: Request, env: Env, actor: UserCtx, id: string): Promise<Response> {
  parseUlid(id);
  const body = await readJson(req);
  const ch = body.channel;
  if (ch !== null && ch !== "main" && ch !== "beta") throw new HttpError(400, "invalid_channel");
  const cur = await env.DB.prepare("SELECT update_channel FROM accounts WHERE id = ?1").bind(id).first<{ update_channel: string | null }>();
  if (!cur) throw new HttpError(404, "account_not_found");
  await env.DB.batch([
    env.DB.prepare("UPDATE accounts SET update_channel = ?1 WHERE id = ?2").bind(ch, id),
    auditStmt(env, actor.email, "account.update_channel", id, { from: cur.update_channel, to: ch }),
  ]);
  return json({ ok: true, channel: ch });
}

export async function setDisabled(env: Env, actor: UserCtx, id: string, disabled: boolean): Promise<Response> {
  parseUlid(id);
  if (!(await accountExists(env, id))) throw new HttpError(404, "account_not_found");
  const [r] = await env.DB.batch([
    env.DB.prepare(
      disabled
        ? "UPDATE accounts SET disabled_at = ?1 WHERE id = ?2 AND disabled_at IS NULL"
        : "UPDATE accounts SET disabled_at = NULL WHERE id = ?2 AND disabled_at IS NOT NULL AND ?1 IS NOT NULL",
    ).bind(Date.now(), id),
    env.DB.prepare(
      "INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, ?4, ?5, NULL WHERE changes() = 1",
    ).bind(ulid(), Date.now(), actor.email, disabled ? "account.disable" : "account.enable", id),
  ]);
  return json({ ok: true, changed: (r?.meta.changes ?? 0) === 1 });
}

/** Admin: set (bytes) or clear (null) the storage override of one account. Audit logged. */
export async function setQuota(req: Request, env: Env, actor: UserCtx, id: string): Promise<Response> {
  parseUlid(id);
  const body = await readJson(req);
  const q = body.quota_bytes;
  if (q !== null && (typeof q !== "number" || !Number.isSafeInteger(q) || q < 0 || q > 2 ** 50)) bad("invalid_quota_bytes");
  const prev = await env.DB.prepare("SELECT quota_bytes FROM accounts WHERE id = ?1").bind(id).first<{ quota_bytes: number | null }>();
  if (!prev) throw new HttpError(404, "account_not_found");
  // as for the default limit: a tiny one would make the next cleanup remove all older versions of the account
  if (q !== null && q < MIN_LIMIT_BYTES) throw new HttpError(400, "quota_below_100_mib", { min_bytes: MIN_LIMIT_BYTES });
  await env.DB.batch([
    env.DB.prepare("UPDATE accounts SET quota_bytes = ?1 WHERE id = ?2").bind(q, id),
    auditStmt(env, actor.email, "account.quota", id, { quota_bytes: q, previous: prev.quota_bytes }),
  ]);
  return json({ ok: true, quota_bytes: q, effective_bytes: q ?? (await loadDefaults(env)).limit_bytes });
}

// ---- identities ----

export async function attachIdentity(req: Request, env: Env, actor: UserCtx, accountId: string): Promise<Response> {
  parseUlid(accountId);
  const body = await readJson(req);
  const email = normalizeEmail(body.email);
  if (!(await accountExists(env, accountId))) throw new HttpError(404, "account_not_found");
  const now = Date.now();
  await guardedBatch(env, [
    guard(env, "EXISTS (SELECT 1 FROM accounts WHERE id = ?1) AND NOT EXISTS (SELECT 1 FROM identities WHERE email = ?2)", accountId, email),
    env.DB.prepare("INSERT INTO identities (email, sub, account_id, created_at) VALUES (?1, NULL, ?2, ?3)").bind(email, accountId, now),
    env.DB.prepare(
      "UPDATE signup_requests SET status = 'approved', decided_at = ?2, decided_by = ?3 WHERE email = ?1 AND status = 'pending'",
    ).bind(email, now, actor.email),
    auditStmt(env, actor.email, "identity.attach", accountId, { email }),
  ]).catch((e) => {
    if (e instanceof HttpError && e.code === "conflict_retry") throw new HttpError(409, "identity_exists");
    throw e;
  });
  return json({ ok: true }, 201);
}

export async function detachIdentity(env: Env, actor: UserCtx, accountId: string, rawEmail: string): Promise<Response> {
  parseUlid(accountId);
  const email = normalizeEmail(rawEmail);
  // One statement: the last identity of an account can never be removed, even by two admins at once.
  const [r] = await env.DB.batch([
    env.DB.prepare(
      `DELETE FROM identities WHERE email = ?1 AND account_id = ?2 AND (SELECT COUNT(*) FROM identities WHERE account_id = ?2) > 1`,
    ).bind(email, accountId),
    env.DB.prepare(
      "INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, 'identity.detach', ?4, ?5 WHERE changes() = 1",
    ).bind(ulid(), Date.now(), actor.email, accountId, JSON.stringify({ email })),
  ]);
  if ((r?.meta.changes ?? 0) === 1) return json({ ok: true });
  const exists = await env.DB.prepare("SELECT 1 AS x FROM identities WHERE email = ?1 AND account_id = ?2").bind(email, accountId).first();
  if (!exists) throw new HttpError(404, "identity_not_found");
  throw new HttpError(409, "last_identity");
}

// ---- signups ----

export async function listSignups(env: Env, url: URL): Promise<Response> {
  const st = url.searchParams.get("status") ?? "pending";
  if (!["pending", "approved", "denied", "all"].includes(st)) bad("invalid_status");
  const { results } = await env.DB.prepare(
    `SELECT email, status, created_at, decided_at, decided_by FROM signup_requests
      WHERE (?1 = 'all' OR status = ?1) ORDER BY created_at DESC LIMIT 200`,
  )
    .bind(st)
    .all();
  return json({ signups: results });
}

export async function approveSignup(req: Request, env: Env, actor: UserCtx, rawEmail: string): Promise<Response> {
  const email = normalizeEmail(rawEmail);
  const body = await readJson(req);
  let accountId: string | null = null;
  if (body.account_id !== undefined && body.account_id !== null) accountId = parseUlid(body.account_id as string, "invalid_account_id");
  const sr = await env.DB.prepare("SELECT status FROM signup_requests WHERE email = ?1").bind(email).first<{ status: string }>();
  // a denied request can be approved after all (a mistake), at once: the 24 hours only hold back asking again
  if (!sr || (sr.status !== "pending" && sr.status !== "denied")) throw new HttpError(404, "no_pending_signup");
  if (await env.DB.prepare("SELECT 1 AS x FROM identities WHERE email = ?1").bind(email).first()) throw new HttpError(409, "identity_exists");
  const now = Date.now();
  let target = accountId;
  const stmts: D1PreparedStatement[] = [];
  if (accountId) {
    if (!(await accountExists(env, accountId))) throw new HttpError(404, "account_not_found");
    stmts.push(
      guard(
        env,
        `EXISTS (SELECT 1 FROM signup_requests WHERE email = ?1 AND status IN ('pending', 'denied'))
         AND NOT EXISTS (SELECT 1 FROM identities WHERE email = ?1) AND EXISTS (SELECT 1 FROM accounts WHERE id = ?2)`,
        email,
        accountId,
      ),
    );
  } else {
    const name = body.name === undefined ? email : validName(body.name, 64);
    target = ulid(now);
    stmts.push(
      guard(env, "EXISTS (SELECT 1 FROM signup_requests WHERE email = ?1 AND status IN ('pending', 'denied')) AND NOT EXISTS (SELECT 1 FROM identities WHERE email = ?1)", email),
      env.DB.prepare("INSERT INTO accounts (id, name, created_at) VALUES (?1, ?2, ?3)").bind(target, name, now),
    );
  }
  stmts.push(
    env.DB.prepare("INSERT INTO identities (email, sub, account_id, created_at) VALUES (?1, NULL, ?2, ?3)").bind(email, target, now),
    env.DB.prepare("UPDATE signup_requests SET status = 'approved', decided_at = ?2, decided_by = ?3 WHERE email = ?1").bind(email, now, actor.email),
    auditStmt(env, actor.email, "signup.approve", email, { account_id: target, new_account: accountId === null, was_denied: sr.status === "denied" }),
  );
  await guardedBatch(env, stmts);
  return json({ ok: true, account_id: target }, 201);
}

export async function denySignup(env: Env, actor: UserCtx, rawEmail: string): Promise<Response> {
  const email = normalizeEmail(rawEmail);
  const now = Date.now();
  const [r] = await env.DB.batch([
    env.DB.prepare("UPDATE signup_requests SET status = 'denied', decided_at = ?2, decided_by = ?3 WHERE email = ?1 AND status = 'pending'").bind(
      email,
      now,
      actor.email,
    ),
    env.DB.prepare(
      "INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, 'signup.deny', ?4, NULL WHERE changes() = 1",
    ).bind(ulid(now), now, actor.email, email),
  ]);
  if ((r?.meta.changes ?? 0) !== 1) throw new HttpError(404, "no_pending_signup");
  return json({ ok: true });
}

// ---- merge ----

/** Merge `source` into `target`: one atomic D1 batch, guarded so a concurrent merge/delete aborts it whole. */
export async function mergeAccounts(req: Request, env: Env, actor: UserCtx, targetRaw: string): Promise<Response> {
  const target = parseUlid(targetRaw);
  const body = await readJson(req);
  const source = parseUlid(body.source as string, "invalid_source");
  if (source === target) bad("same_account");
  const [t, s] = await env.DB.batch([
    env.DB.prepare("SELECT 1 AS x FROM accounts WHERE id = ?1").bind(target),
    env.DB.prepare(
      `SELECT (SELECT COUNT(*) FROM identities WHERE account_id = ?1) AS identities,
              (SELECT COUNT(*) FROM devices WHERE account_id = ?1) AS devices,
              (SELECT COUNT(*) FROM profiles WHERE account_id = ?1) AS profiles
         WHERE EXISTS (SELECT 1 FROM accounts WHERE id = ?1)`,
    ).bind(source),
  ]);
  const counts = s?.results[0] as { identities: number; devices: number; profiles: number } | undefined;
  if (!t?.results.length || !counts) throw new HttpError(404, "account_not_found");
  const db = env.DB;
  const diagAnswers = await diagBeforeMerge(env, target, source);
  await guardedBatch(env, [
    guard(env, "(SELECT COUNT(*) FROM accounts WHERE id IN (?1, ?2)) = 2", target, source),
    // a start over under way (startover.ts) finishes first
    guard(env, "NOT EXISTS (SELECT 1 FROM key_resets WHERE account_id IN (?1, ?2))", target, source),
    // computers of the source still have to hear of its removed profiles
    env.DB.prepare("UPDATE removed_profiles SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    // name clashes get a suffix (the moved profile, not the existing one)
    db
      .prepare(
        `UPDATE profiles SET name = name || ' (merged)'
          WHERE account_id = ?2 AND deleted_at IS NULL
            AND EXISTS (SELECT 1 FROM profiles t WHERE t.account_id = ?1 AND t.deleted_at IS NULL AND t.name = profiles.name)`,
      )
      .bind(target, source),
    db.prepare("UPDATE profiles SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    // what a computer said about its keys was said of its old account
    db.prepare("UPDATE devices SET keys_reported_at = 0 WHERE account_id IN (?1, ?2) AND keys_reported_at IS NOT NULL").bind(target, source),
    db.prepare("UPDATE devices SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    db.prepare("UPDATE identities SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    db.prepare("UPDATE account_keys SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    db.prepare("UPDATE key_endorsements SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    db.prepare("UPDATE enrollments SET account_id = ?1 WHERE account_id = ?2").bind(target, source),
    db.prepare("INSERT OR IGNORE INTO blob_owners (account_id, blob_id) SELECT ?1, blob_id FROM blob_owners WHERE account_id = ?2").bind(target, source),
    db.prepare("DELETE FROM blob_owners WHERE account_id = ?1").bind(source),
    // the target's primary key stays primary; it only adopts the source's if it had none
    db
      .prepare(
        "UPDATE accounts SET primary_key_id = (SELECT primary_key_id FROM accounts WHERE id = ?2) WHERE id = ?1 AND primary_key_id IS NULL",
      )
      .bind(target, source),
    db.prepare("DELETE FROM accounts WHERE id = ?1").bind(source),
    recomputeAccountStmt(env, target), // the target now owns the source's blobs too
    auditStmt(env, actor.email, "account.merge", target, { source, ...counts }),
  ]);
  await diagMerge(env, target, source, diagAnswers);
  return json({ ok: true, merged: counts });
}

// ---- admins ----

export async function listAdmins(env: Env): Promise<Response> {
  const { results } = await env.DB.prepare("SELECT email, added_by, added_at FROM admins ORDER BY added_at").all<Row>();
  const out: Row[] = results.map((r) => ({ ...r, bootstrap: false, removable: true }));
  for (const e of bootstrapAdmins(env)) {
    const existing = out.find((o) => o.email === e);
    if (existing) Object.assign(existing, { bootstrap: true, removable: false });
    else out.push({ email: e, added_by: null, added_at: null, bootstrap: true, removable: false });
  }
  return json({ admins: out });
}

export async function addAdmin(req: Request, env: Env, actor: UserCtx): Promise<Response> {
  const body = await readJson(req);
  const email = normalizeEmail(body.email);
  const now = Date.now();
  const [r] = await env.DB.batch([
    env.DB.prepare("INSERT OR IGNORE INTO admins (email, added_by, added_at) VALUES (?1, ?2, ?3)").bind(email, actor.email, now),
    env.DB.prepare(
      "INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, 'admin.add', ?4, NULL WHERE changes() = 1",
    ).bind(ulid(now), now, actor.email, email),
  ]);
  return json({ ok: true, added: (r?.meta.changes ?? 0) === 1 }, (r?.meta.changes ?? 0) === 1 ? 201 : 200);
}

export async function removeAdmin(env: Env, actor: UserCtx, rawEmail: string): Promise<Response> {
  const email = normalizeEmail(rawEmail);
  const boot = bootstrapAdmins(env);
  if (boot.has(email)) throw new HttpError(409, "bootstrap_admin");
  // Atomic last-admin rule: without a bootstrap admin the last DB admin stays.
  const [r] = await env.DB.batch([
    env.DB.prepare("DELETE FROM admins WHERE email = ?1 AND (?2 = 1 OR (SELECT COUNT(*) FROM admins) > 1)").bind(email, boot.size > 0 ? 1 : 0),
    env.DB.prepare(
      "INSERT INTO audit_log (id, at, actor_email, action, target, detail) SELECT ?1, ?2, ?3, 'admin.remove', ?4, NULL WHERE changes() = 1",
    ).bind(ulid(), Date.now(), actor.email, email),
  ]);
  if ((r?.meta.changes ?? 0) === 1) return json({ ok: true });
  const exists = await env.DB.prepare("SELECT 1 AS x FROM admins WHERE email = ?1").bind(email).first();
  if (!exists) throw new HttpError(404, "admin_not_found");
  throw new HttpError(409, "last_admin");
}

// ---- devices and audit ----

export async function adminRevokeDevice(env: Env, actor: UserCtx, did: string): Promise<Response> {
  parseUlid(did);
  const acc = await env.DB.prepare("SELECT account_id FROM devices WHERE id = ?1").bind(did).first<{ account_id: string | null }>();
  if (!acc || !(await revokeDevice(env, did))) throw new HttpError(404, "device_not_found");
  await auditStmt(env, actor.email, "device.revoke", did, { account_id: acc.account_id, by_admin: true }).run();
  return json({ ok: true });
}

export async function auditPage(env: Env, url: URL): Promise<Response> {
  const lim = url.searchParams.get("limit");
  let limit = 50;
  if (lim !== null) {
    if (!/^\d{1,3}$/.test(lim)) bad("invalid_limit");
    limit = Math.min(Math.max(parseInt(lim, 10), 1), 200);
  }
  const before = url.searchParams.get("before");
  const beforeId = before ? parseUlid(before, "invalid_before") : null;
  const { results } = await env.DB.prepare(
    `SELECT id, at, actor_email, action, target, detail FROM audit_log WHERE (?1 IS NULL OR id < ?1) ORDER BY id DESC LIMIT ?2`,
  )
    .bind(beforeId, limit)
    .all<Row>();
  return json({
    entries: results.map((r) => ({ ...r, detail: r.detail ? safeParse(r.detail as string) : null })),
    next_before: results.length === limit ? (results[results.length - 1]!.id as string) : null,
  });
}

function safeParse(s: string): unknown {
  try {
    return JSON.parse(s);
  } catch {
    return null;
  }
}
