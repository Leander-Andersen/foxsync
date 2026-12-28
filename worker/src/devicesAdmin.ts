// Administration of computers: the list, one computer, revoking, blocking (DESIGN section 99).
// Every function here is called by the website's route and by the CLI's route; the route checks that the caller is an
// administrator. No answer, audit line or error carries a hardware hash.
import { asAdmin } from "./admins";
import { revokeStmts, type Actor } from "./auth";
import { forgetDevice } from "./diag/store";
import { healthOf } from "./health";
import {
  MATCHES,
  blockable,
  blocksSharing,
  bumpGen,
  commonHashes,
  compare,
  countParts,
  currentKey,
  partsOfDevices,
  refreshMatches,
  refusals,
  type HwValue,
  type Match,
} from "./hardware";
import { cursorValues, foldSql, pageOf, parsePage, searchWords, type CursorType } from "./paging";
import { HttpError, ULID_RE, auditIfChangedStmt, auditStmt, bad, json, parseUlid, readJson, ulid } from "./util";

export const STALE_DAYS = 14;
const MAX_SAME = 50;
const MAX_ALSO = 20;
const MAX_REASON = 500;

/** Who is asking: the account they are signed in to (website) or the computer they ask from (CLI). */
export interface Caller {
  accountId?: string | null;
  deviceId?: string | null;
}

interface DeviceRow {
  id: string;
  name: string;
  account_id: string | null;
  account_name: string | null;
  emails: string | null;
  agent_version: string | null;
  last_seen_at: number | null;
  created_at: number;
  revoked_at: number | null;
  blocked: number;
  matches: number;
  known: number;
  hardware_state: string | null;
  health: string | null;
  health_at: number | null;
  health_version: string | null;
}

const BLOCKED = "EXISTS (SELECT 1 FROM hardware_blocks b WHERE b.device_id = d.id)";
/** Whether the computer has parts that can be compared now; `key` is the placeholder of the current key id ('' = none). */
const known = (key: string) =>
  `(CASE WHEN ${key} = '' THEN COALESCE(d.hardware_state, '') = 'known' ELSE EXISTS (SELECT 1 FROM device_hardware h WHERE h.device_id = d.id AND h.key_id = ${key}) END)`;
const columns = (key: string) =>
  `d.id AS id, d.name AS name, d.account_id AS account_id, a.name AS account_name,
   (SELECT json_group_array(email) FROM identities i WHERE i.account_id = d.account_id) AS emails,
   d.agent_version AS agent_version, d.last_seen_at AS last_seen_at, d.created_at AS created_at, d.revoked_at AS revoked_at,
   ${BLOCKED} AS blocked, ${MATCHES(key)} AS matches, ${known(key)} AS known, d.hardware_state AS hardware_state,
   d.health AS health, d.health_at AS health_at, d.health_version AS health_version`;
const FROM = "FROM devices d LEFT JOIN accounts a ON a.id = d.account_id";
/** A connected computer that has the hardware of a blocked one. */
const INSIDE = (key: string) => `d.revoked_at IS NULL AND NOT ${BLOCKED} AND ${MATCHES(key)}`;

function emails(json: string | null): string[] {
  try {
    return (JSON.parse(json ?? "[]") as string[]).sort();
  } catch {
    return [];
  }
}

function shape(r: DeviceRow) {
  return {
    id: r.id,
    name: r.name,
    account: { id: r.account_id, name: r.account_name ?? "", emails: emails(r.emails) },
    agent_version: r.agent_version,
    last_seen_at: r.last_seen_at,
    created_at: r.created_at,
    revoked_at: r.revoked_at,
    blocked: r.blocked === 1,
    health: healthOf(r),
    hardware: r.known === 1 ? "known" : r.hardware_state === "virtual" ? "virtual" : "none",
  };
}

type Sort = "seen" | "name" | "person";
const SORTS: Record<Sort, { keys: string[]; types: CursorType[]; desc: boolean }> = {
  seen: { keys: ["COALESCE(d.last_seen_at, 0)", "d.id"], types: ["number", "string"], desc: true },
  name: { keys: [foldSql("d.name"), "d.id"], types: ["string", "string"], desc: false },
  person: { keys: [foldSql("COALESCE(a.name, '')"), foldSql("d.name"), "d.id"], types: ["string", "string", "string"], desc: false },
};

/** GET .../devices?q=&state=&version=&account=&hardware=&sort=&limit=&cursor= */
export async function listDevicesAdmin(env: Env, url: URL, caller: Caller): Promise<Response> {
  const page = parsePage(url, { max: 200, dflt: 50 });
  const param = (name: string, allowed: readonly string[]) => {
    const v = url.searchParams.get(name) ?? "";
    if (v !== "" && !allowed.includes(v)) bad("invalid_filter");
    return v;
  };
  const state = param("state", ["connected", "revoked", "blocked", "stale", "matches_block"]);
  const hardware = param("hardware", ["known", "virtual", "none"]);
  const sort = SORTS[(param("sort", ["seen", "name", "person"]) || "seen") as Sort];
  const version = url.searchParams.get("version") ?? "";
  if (version.length > 64) bad("invalid_filter");
  const account = url.searchParams.get("account") ?? "";
  if (account !== "") parseUlid(account, "invalid_account_id");
  const cur = await currentKey(env);

  const where: string[] = [];
  const binds: unknown[] = [cur.keyId];
  const p = (v: unknown) => `?${binds.push(v)}`;
  if (state === "connected") where.push("d.revoked_at IS NULL");
  if (state === "revoked") where.push(`d.revoked_at IS NOT NULL AND NOT ${BLOCKED}`);
  if (state === "blocked") where.push(BLOCKED);
  if (state === "matches_block") where.push(INSIDE("?1"));
  if (state === "stale") where.push(`d.revoked_at IS NULL AND COALESCE(d.last_seen_at, d.created_at) < ${p(Date.now() - STALE_DAYS * 86_400_000)}`);
  if (hardware === "known") where.push(known("?1"));
  if (hardware === "virtual") where.push(`NOT ${known("?1")} AND COALESCE(d.hardware_state, '') = 'virtual'`);
  if (hardware === "none") where.push(`NOT ${known("?1")} AND COALESCE(d.hardware_state, '') != 'virtual'`);
  if (version === "unknown") where.push("d.agent_version IS NULL");
  else if (version !== "") where.push(`d.agent_version = ${p(version)}`);
  if (account !== "") where.push(`d.account_id = ${p(account)}`);
  for (const word of searchWords(page.q)) {
    const w = p(word);
    where.push(
      `(instr(${foldSql("d.name")}, ${w}) > 0 OR instr(${foldSql("COALESCE(a.name, '')")}, ${w}) > 0
        OR EXISTS (SELECT 1 FROM identities i WHERE i.account_id = d.account_id AND instr(lower(i.email), ${w}) > 0))`,
    );
  }
  // ?1 is always used, so that the numbering holds for the count as well
  where.push("?1 IS NOT NULL");
  const count = env.DB.prepare(`SELECT COUNT(*) AS n ${FROM} WHERE ${where.join(" AND ")}`).bind(...binds);

  if (page.cursor) {
    const v = cursorValues(page.cursor, sort.types);
    where.push(`(${sort.keys.join(", ")}) ${sort.desc ? "<" : ">"} (${v.map((x) => p(x)).join(", ")})`);
  }
  const limit = p(page.limit + 1);
  const rows = env.DB.prepare(
    `SELECT ${columns("?1")}, ${sort.keys.map((k, i) => `${k} AS k${i}`).join(", ")} ${FROM}
      WHERE ${where.join(" AND ")} ORDER BY ${sort.keys.map((k) => k + (sort.desc ? " DESC" : "")).join(", ")} LIMIT ${limit}`,
  ).bind(...binds);

  const [rCount, rRows, rAll, rVersions, rStale, rGone, rRefused] = await env.DB.batch([
    count,
    rows,
    env.DB.prepare(
      `SELECT COUNT(*) AS n, COUNT(CASE WHEN ${BLOCKED} THEN 1 END) AS blocked,
              COUNT(CASE WHEN ${INSIDE("?1")} THEN 1 END) AS matches_block,
              COUNT(CASE WHEN d.revoked_at IS NULL AND NOT ${known("?1")} THEN 1 END) AS without_hardware FROM devices d`,
    ).bind(cur.keyId),
    env.DB.prepare("SELECT DISTINCT agent_version AS version FROM devices WHERE agent_version IS NOT NULL ORDER BY agent_version DESC LIMIT 100"),
    // blocks match nobody without the SETTINGS_KEY they were made with
    env.DB.prepare("SELECT COUNT(*) AS n FROM hardware_blocks WHERE ?1 = '' OR key_id != ?1").bind(cur.keyId),
    // the computer is gone (its account was deleted), the block is not
    env.DB.prepare(
      `SELECT device_id AS id, blocked_at AS at, blocked_by AS by FROM hardware_blocks b
        WHERE NOT EXISTS (SELECT 1 FROM devices d WHERE d.id = b.device_id) ORDER BY blocked_at DESC LIMIT 100`,
    ),
    env.DB.prepare("SELECT COUNT(*) AS n FROM hardware_refusals WHERE allowed_at IS NULL"),
  ]);
  const paged = pageOf((rRows?.results ?? []) as unknown as (DeviceRow & Record<string, string | number>)[], page.limit, (r) => sort.keys.map((_, i) => r["k" + i]!));

  return json({
    devices: paged.rows.map((r) => ({
      ...shape(r),
      matches_block: r.matches === 1,
      own_account: !!caller.accountId && r.account_id === caller.accountId,
      own_computer: r.id === caller.deviceId,
    })),
    next_cursor: paged.next_cursor,
    total: (rCount?.results[0] as { n: number }).n,
    counts: rAll?.results[0] as { n: number; blocked: number; matches_block: number; without_hardware: number },
    versions: (rVersions?.results ?? []).map((r) => (r as { version: string }).version),
    blocking: cur.blocking,
    stale_blocks: (rStale?.results[0] as { n: number }).n,
    orphan_blocks: rGone?.results ?? [],
    refused: (rRefused?.results[0] as { n: number }).n,
  });
}

async function deviceRow(env: Env, did: string, key: string): Promise<DeviceRow> {
  parseUlid(did);
  const r = await env.DB.prepare(`SELECT ${columns("?2")} ${FROM} WHERE d.id = ?1`).bind(did, key).first<DeviceRow>();
  if (!r) throw new HttpError(404, "device_not_found");
  return r;
}

/** The parts of one computer: what it reported, or, when that is gone, what its block kept. */
async function valuesOf(env: Env, ids: string[], key: string): Promise<Map<string, HwValue[]>> {
  const out = await partsOfDevices(env, ids, key);
  const rest = ids.filter((id) => !out.has(id));
  if (!key || !rest.length) return out;
  const { results } = await env.DB.prepare(
    `SELECT b.device_id AS owner, p.part AS part, p.kind AS kind, p.hash AS hash FROM hardware_blocks b JOIN hardware_block_parts p ON p.block_id = b.id
      WHERE b.device_id IN (SELECT value FROM json_each(?1)) AND b.key_id = ?2`,
  )
    .bind(JSON.stringify(rest), key)
    .all<HwValue & { owner: string }>();
  for (const { owner, ...v } of results) out.set(owner, [...(out.get(owner) ?? []), v]);
  return out;
}

/** Other computers that share at least one part with these values, the best match first. */
async function sameHardware(env: Env, did: string, values: HwValue[], key: string) {
  const none = { list: [] as (ReturnType<typeof shape> & Match)[], ignore: new Set<string>(), values: new Map<string, HwValue[]>() };
  if (!values.length) return none;
  const hashes = values.map((v) => v.hash);
  const ignore = await commonHashes(env, hashes, key);
  const telling = JSON.stringify(hashes.filter((h) => !ignore.has(h)));
  const { results: found } = await env.DB.prepare(
    `SELECT d.id AS id FROM (
       SELECT device_id AS id FROM device_hardware WHERE hash IN (SELECT value FROM json_each(?1)) AND key_id = ?2
       UNION SELECT b.device_id FROM hardware_blocks b JOIN hardware_block_parts p ON p.block_id = b.id
              WHERE p.hash IN (SELECT value FROM json_each(?1)) AND b.key_id = ?2) x JOIN devices d ON d.id = x.id
      WHERE d.id != ?3 ORDER BY d.revoked_at IS NOT NULL, d.created_at DESC, d.id DESC LIMIT ${MAX_SAME}`,
  )
    .bind(telling, key, did)
    .all<{ id: string }>();
  const ids = found.map((r) => r.id);
  if (!ids.length) return { ...none, ignore };
  const [theirs, rows] = await Promise.all([
    valuesOf(env, ids, key),
    env.DB.prepare(`SELECT ${columns("?2")} ${FROM} WHERE d.id IN (SELECT value FROM json_each(?1))`).bind(JSON.stringify(ids), key).all<DeviceRow>(),
  ]);
  const list = rows.results
    .map((r) => ({ r, m: compare(values, theirs.get(r.id) ?? [], ignore) }))
    .filter((x) => x.m.shared > 0)
    .sort((a, b) => b.m.shared - a.m.shared || (a.r.revoked_at === null ? 0 : 1) - (b.r.revoked_at === null ? 0 : 1) || b.r.created_at - a.r.created_at)
    .map(({ r, m }) => ({ ...shape(r), ...m }));
  return { list, ignore, values: theirs };
}

/** The names of blocked computers; one that is gone with its account has none. */
async function namesOf(env: Env, ids: string[]): Promise<Map<string, string>> {
  if (!ids.length) return new Map();
  const { results } = await env.DB.prepare("SELECT id, name FROM devices WHERE id IN (SELECT value FROM json_each(?1))")
    .bind(JSON.stringify(ids))
    .all<{ id: string; name: string }>();
  return new Map(results.map((r) => [r.id, r.name]));
}
const GONE = "a computer of a deleted account";

/** The blocks, other than its own, that refuse these values. */
async function otherBlocks(env: Env, did: string, values: HwValue[], key: string) {
  const hits = refusals(await blocksSharing(env, values.map((v) => v.hash), key), values).filter((h) => h.block.device_id !== did);
  const names = await namesOf(env, hits.map((h) => h.block.device_id));
  return hits.map((h) => ({ id: h.block.device_id, name: names.get(h.block.device_id) ?? GONE, board_only: h.m.board_only }));
}

/** GET .../devices/:did */
/**
 * A row when the computer may be the only one with a key of its account (DESIGN section 105): no OTHER computer has
 * itself shown that it holds it. Its keys: what it was sent or has shown; one that never said anything may hold any.
 */
const ONLY_KEY_SQL = `SELECT 1 AS x FROM devices me JOIN account_keys k ON k.account_id = me.account_id
  WHERE me.id = ?1 AND me.revoked_at IS NULL
    AND (EXISTS (SELECT 1 FROM device_keys d WHERE d.device_id = me.id AND d.key_id = k.key_id)
      OR EXISTS (SELECT 1 FROM key_signs s WHERE s.device_id = me.id AND s.key_id = k.key_id)
      OR (COALESCE(me.keys_reported_at, 0) = 0
        AND NOT EXISTS (SELECT 1 FROM device_keys d JOIN account_keys a ON a.key_id = d.key_id AND a.account_id = me.account_id WHERE d.device_id = me.id)
        AND NOT EXISTS (SELECT 1 FROM key_signs s JOIN account_keys a ON a.key_id = s.key_id AND a.account_id = me.account_id WHERE s.device_id = me.id)))
    AND NOT EXISTS (SELECT 1 FROM devices o JOIN key_signs g ON g.device_id = o.id
      WHERE o.account_id = me.account_id AND o.id <> me.id AND o.revoked_at IS NULL AND COALESCE(o.keys_reported_at, 0) > 0 AND g.key_id = k.key_id)
  LIMIT 1`;

export async function deviceDetail(env: Env, did: string, caller: Caller): Promise<Response> {
  const cur = await currentKey(env);
  const row = await deviceRow(env, did, cur.keyId);
  const values = (await valuesOf(env, [did], cur.keyId)).get(did) ?? [];
  const [same, others, [rBlock, rProfiles, rAudit, rOnly]] = await Promise.all([
    sameHardware(env, did, values, cur.keyId),
    otherBlocks(env, did, values, cur.keyId),
    env.DB.batch([
      env.DB.prepare(
        `SELECT blocked_at AS at, blocked_by AS by, reason, key_id,
                (SELECT COUNT(*) FROM hardware_exceptions e WHERE e.block_id = b.id) AS let_in FROM hardware_blocks b WHERE device_id = ?1`,
      ).bind(did),
      env.DB.prepare(
        `SELECT DISTINCT p.name AS name, v.family AS family, v.local_name AS local_name FROM device_variants v
           JOIN profiles p ON p.id = v.profile_id WHERE v.device_id = ?1 AND p.deleted_at IS NULL ORDER BY p.name LIMIT 100`,
      ).bind(did),
      env.DB.prepare("SELECT at, actor_email AS actor, action FROM audit_log WHERE target = ?1 ORDER BY id DESC LIMIT 20").bind(did),
      env.DB.prepare(ONLY_KEY_SQL).bind(did),
    ]),
  ]);
  const block = rBlock?.results[0] as { at: number; by: string; reason: string | null; key_id: string; let_in: number } | undefined;
  const can = blockable(values, same.ignore);
  return json({
    ...shape(row),
    matches_block: others.length > 0,
    own_account: !!caller.accountId && row.account_id === caller.accountId,
    own_computer: did === caller.deviceId,
    only_key: (rOnly?.results.length ?? 0) > 0,
    parts: countParts(values),
    parts_telling: compare(values, values, same.ignore).of,
    blockable: cur.blocking !== "ok" ? cur.blocking : can,
    blocking: cur.blocking,
    same: same.list,
    // stale: it refuses nobody now, without the SETTINGS_KEY it was made with
    block: block ? { at: block.at, by: block.by, reason: block.reason, stale: block.key_id !== cur.keyId, let_in: block.let_in } : null,
    block_matches: others,
    profiles: rProfiles?.results ?? [],
    audit: rAudit?.results ?? [],
  });
}

function deviceList(v: unknown): string[] {
  if (v === undefined) return [];
  if (!Array.isArray(v) || v.length > MAX_ALSO || v.some((x) => typeof x !== "string" || !ULID_RE.test(x))) bad("invalid_id");
  return [...new Set(v as string[])];
}

/**
 * POST .../devices/:did/block {reason?, also?, confirm_own?}: blocks the computer and the ones in `also` (each must
 * share hardware with it), and revokes them all, in one transaction. The parts stored are the ones that were read and
 * shown here; one in `also` with too little to recognise it is only revoked, and the answer says so.
 */
export async function blockDevice(req: Request, env: Env, actor: Actor, did: string, caller: Caller): Promise<Response> {
  parseUlid(did);
  const body = await readJson(req);
  const reason = body.reason === undefined ? "" : body.reason;
  if (typeof reason !== "string" || reason.length > MAX_REASON || /[\u0000-\u0008\u000b-\u001f\u007f]/.test(reason)) bad("invalid_reason");
  const also = deviceList(body.also).filter((id) => id !== did);
  const cur = await currentKey(env);
  if (cur.blocking !== "ok") throw new HttpError(409, cur.blocking);
  const row = await deviceRow(env, did, cur.keyId);
  if (row.blocked) throw new HttpError(409, "already_blocked");
  const values = (await partsOfDevices(env, [did], cur.keyId)).get(did) ?? [];
  const same = await sameHardware(env, did, values, cur.keyId);
  const can = blockable(values, same.ignore);
  if (can !== "ok") throw new HttpError(409, can);
  const extra = also.map((id) => {
    const s = same.list.find((x) => x.id === id);
    if (!s) throw new HttpError(400, "not_same_hardware");
    return s;
  });
  const targets = [{ id: row.id, account: row.account_id, values, common: same.ignore }];
  const revokeOnly: { id: string; name: string; account: string | null }[] = [];
  for (const s of extra) {
    if (s.blocked) continue;
    const theirs = same.values.get(s.id) ?? [];
    const common = await commonHashes(env, theirs.map((v) => v.hash), cur.keyId);
    if (blockable(theirs, common) === "ok") targets.push({ id: s.id, account: s.account.id, values: theirs, common });
    else revokeOnly.push({ id: s.id, name: s.name, account: s.account.id });
  }
  // nobody cuts off the computer they are working on without having been told
  const ids = [...targets, ...revokeOnly].map((t) => t.id);
  if (caller.deviceId) {
    const own = (await partsOfDevices(env, [caller.deviceId], cur.keyId)).get(caller.deviceId) ?? [];
    if (ids.includes(caller.deviceId) || compare(values, own, same.ignore).match) throw new HttpError(409, "own_computer");
  } else if (body.confirm_own !== true && [...targets, ...revokeOnly].some((t) => t.account === (caller.accountId ?? "-"))) {
    throw new HttpError(409, "own_computer");
  }

  const now = Date.now();
  const stmts: D1PreparedStatement[] = [bumpGen(env)];
  const cut = (id: string) => [
    env.DB.prepare("UPDATE devices SET revoked_at = ?1 WHERE id = ?2 AND revoked_at IS NULL").bind(now, id),
    env.DB.prepare("DELETE FROM access_tokens WHERE device_id = ?1").bind(id),
    env.DB.prepare("DELETE FROM refresh_tokens WHERE device_id = ?1").bind(id),
  ];
  for (const t of targets) {
    const blockId = ulid(now);
    const parts = t.values.map((v) => ({ ...v, common: t.common.has(v.hash) ? 1 : 0 }));
    stmts.push(
      env.DB.prepare(
        `INSERT OR IGNORE INTO hardware_blocks (id, device_id, account_id, key_id, reason, blocked_by, blocked_at)
         SELECT ?1, id, account_id, ?3, ?4, ?5, ?6 FROM devices WHERE id = ?2`,
      ).bind(blockId, t.id, cur.keyId, reason.trim() || null, actor.label, now),
      env.DB.prepare(
        `INSERT OR IGNORE INTO hardware_block_parts (block_id, part, kind, hash, common)
         SELECT ?1, json_extract(value, '$.part'), json_extract(value, '$.kind'), json_extract(value, '$.hash'), json_extract(value, '$.common')
           FROM json_each(?2) WHERE EXISTS (SELECT 1 FROM hardware_blocks WHERE id = ?1)`,
      ).bind(blockId, JSON.stringify(parts)),
      ...cut(t.id),
      auditStmt(env, actor.label, "device.block", t.id, { with: t.id === did ? undefined : did }),
    );
  }
  for (const t of revokeOnly) stmts.push(...cut(t.id), auditStmt(env, actor.label, "device.revoke", t.id, { account_id: t.account, by_admin: true }));
  await asAdmin(env, actor, stmts);
  // only values that tell something can make another computer look like these
  await refreshMatches(env, targets.flatMap((t) => t.values.map((v) => v.hash).filter((h) => !t.common.has(h))), cur.keyId);
  for (const id of ids) await forgetDevice(env, id); // blocked computers are removed ones: their diagnostics go
  return json({ ok: true, blocked: targets.map((t) => t.id), revoked_only: revokeOnly.map((t) => ({ id: t.id, name: t.name })) });
}

/** POST .../devices/:did/unblock {also?}: the computers stay revoked and may ask to connect again. */
export async function unblockDevice(req: Request, env: Env, actor: Actor, did: string): Promise<Response> {
  parseUlid(did);
  const body = await readJson(req);
  const also = deviceList(body.also);
  const cur = await currentKey(env); // unblocking works without the key too
  const { results } = await env.DB.prepare("SELECT device_id AS id FROM hardware_blocks WHERE device_id IN (SELECT value FROM json_each(?1))")
    .bind(JSON.stringify([did, ...also]))
    .all<{ id: string }>();
  const ids = results.map((r) => r.id);
  if (!ids.includes(did)) throw new HttpError(404, "not_blocked");
  const values = (await valuesOf(env, [did], cur.keyId)).get(did) ?? [];
  const lifted = [...(await valuesOf(env, ids, cur.keyId)).values()].flat().map((v) => v.hash);
  const blockOf = "SELECT id FROM hardware_blocks WHERE device_id = ?1";
  await asAdmin(env, actor, [
    bumpGen(env),
    ...ids.flatMap((id) => [
      env.DB.prepare(`DELETE FROM hardware_block_parts WHERE block_id IN (${blockOf})`).bind(id),
      env.DB.prepare(`DELETE FROM hardware_exceptions WHERE block_id IN (${blockOf})`).bind(id),
      env.DB.prepare("DELETE FROM hardware_blocks WHERE device_id = ?1").bind(id),
      auditStmt(env, actor.label, "device.unblock", id),
    ]),
  ]);
  await refreshMatches(env, lifted, cur.keyId);
  // what would still refuse this computer
  return json({ ok: true, unblocked: ids, still_blocked_by: await otherBlocks(env, did, values, cur.keyId) });
}

// ---- refusals ----

interface RefusalRow {
  id: string;
  at: number;
  user_code: string;
  account_id: string | null;
  account_name: string | null;
  emails: string | null;
  name: string;
  block_device_id: string;
  block_name: string | null;
  kinds: string;
  shared: number;
  of_parts: number;
  allowed_at: number | null;
  allowed_by: string | null;
}

/** GET .../refusals?q=&limit=&cursor=: who was turned away, newest first, found by code, computer, person or address. */
export async function listRefusals(env: Env, url: URL): Promise<Response> {
  const page = parsePage(url, { max: 200, dflt: 50 });
  const where = ["1 = 1"];
  const binds: unknown[] = [];
  const p = (v: unknown) => `?${binds.push(v)}`;
  for (const word of searchWords(page.q)) {
    const w = p(word);
    // the code as it is read out, with or without its dash
    const code = p(word.replace(/-/g, ""));
    where.push(
      `(instr(replace(lower(r.user_code), '-', ''), ${code}) > 0 OR instr(${foldSql("r.name")}, ${w}) > 0
        OR instr(${foldSql("COALESCE(a.name, '')")}, ${w}) > 0
        OR EXISTS (SELECT 1 FROM identities i WHERE i.account_id = r.account_id AND instr(lower(i.email), ${w}) > 0))`,
    );
  }
  const from = "FROM hardware_refusals r LEFT JOIN accounts a ON a.id = r.account_id";
  const count = env.DB.prepare(`SELECT COUNT(*) AS n ${from} WHERE ${where.join(" AND ")}`).bind(...binds);
  if (page.cursor) {
    const [at, id] = cursorValues(page.cursor, ["number", "string"]);
    where.push(`(r.at, r.id) < (${p(at)}, ${p(id)})`);
  }
  const limit = p(page.limit + 1);
  const [rCount, rRows] = await env.DB.batch([
    count,
    env.DB.prepare(
      `SELECT r.id AS id, r.at AS at, r.user_code AS user_code, r.account_id AS account_id, a.name AS account_name,
              (SELECT json_group_array(email) FROM identities i WHERE i.account_id = r.account_id) AS emails, r.name AS name,
              r.block_device_id AS block_device_id, (SELECT name FROM devices d WHERE d.id = r.block_device_id) AS block_name,
              r.kinds AS kinds, r.shared AS shared, r.of_parts AS of_parts, r.allowed_at AS allowed_at, r.allowed_by AS allowed_by
         ${from} WHERE ${where.join(" AND ")} ORDER BY r.at DESC, r.id DESC LIMIT ${limit}`,
    ).bind(...binds),
  ]);
  const paged = pageOf((rRows?.results ?? []) as unknown as RefusalRow[], page.limit, (r) => [r.at, r.id]);
  return json({
    refusals: paged.rows.map((r) => {
      const matched = JSON.parse(r.kinds) as string[];
      return {
        id: r.id,
        at: r.at,
        code: r.user_code,
        name: r.name,
        account: { id: r.account_id, name: r.account_name ?? "", emails: emails(r.emails) },
        block: { id: r.block_device_id, name: r.block_name },
        matched,
        shared: r.shared,
        of: r.of_parts,
        board_only: r.shared === 2 && matched.includes("board") && matched.includes("nic"),
        allowed_at: r.allowed_at,
        allowed_by: r.allowed_by,
      };
    }),
    next_cursor: paged.next_cursor,
    total: (rCount?.results[0] as { n: number }).n,
  });
}

/**
 * POST .../refusals/:rid/allow: lets that one computer in, with an exception on every block that refuses it. The blocks
 * stay for everybody else.
 */
export async function allowRefused(env: Env, actor: Actor, rid: string): Promise<Response> {
  parseUlid(rid, "refusal_not_found");
  const cur = await currentKey(env);
  if (cur.blocking !== "ok") throw new HttpError(409, cur.blocking);
  const r = await env.DB.prepare("SELECT name, account_id, parts, key_id FROM hardware_refusals WHERE id = ?1")
    .bind(rid)
    .first<{ name: string; account_id: string | null; parts: string; key_id: string }>();
  if (!r) throw new HttpError(404, "refusal_not_found");
  if (r.key_id !== cur.keyId) throw new HttpError(409, "refusal_stale");
  const values = JSON.parse(r.parts) as HwValue[];
  const hits = refusals(await blocksSharing(env, values.map((v) => v.hash), cur.keyId), values);
  const now = Date.now();
  await asAdmin(env, actor, [
    bumpGen(env),
    ...hits.flatMap(({ block }) => [
      env.DB.prepare("INSERT INTO hardware_exceptions (id, block_id, parts, made_by, made_at) SELECT ?1, id, ?3, ?4, ?5 FROM hardware_blocks WHERE id = ?2").bind(
        ulid(now),
        block.id,
        r.parts,
        actor.label,
        now,
      ),
      auditStmt(env, actor.label, "device.allow", block.device_id, { refusal: rid, name: r.name, account_id: r.account_id }),
    ]),
    env.DB.prepare("UPDATE hardware_refusals SET allowed_at = ?2, allowed_by = ?3 WHERE id = ?1").bind(rid, now, actor.label),
  ]);
  await refreshMatches(env, values.map((v) => v.hash), cur.keyId);
  return json({ ok: true, blocks: hits.length });
}

export async function adminRevokeDevice(env: Env, actor: Actor, did: string): Promise<Response> {
  parseUlid(did);
  const acc = await env.DB.prepare("SELECT account_id FROM devices WHERE id = ?1").bind(did).first<{ account_id: string | null }>();
  if (!acc) throw new HttpError(404, "device_not_found");
  const [revoked, ...rest] = revokeStmts(env, did, Date.now());
  // the line right after the statement whose changes() it looks at
  const [r] = await asAdmin(env, actor, [revoked!, auditIfChangedStmt(env, actor.label, "device.revoke", did, { account_id: acc.account_id, by_admin: true }), ...rest]);
  if ((r?.meta.changes ?? 0) === 0) throw new HttpError(404, "device_not_found");
  await forgetDevice(env, did); // its diagnostics go with it
  return json({ ok: true });
}
