// Administration of computers: the list, one computer, revoking, blocking (DESIGN section 99).
// Every function here is called by the website's route and by the CLI's route; the route checks that the caller is an
// administrator. No answer, audit line or error carries a hardware hash.
import { revokeDevice, type Actor } from "./auth";
import {
  blockable,
  blocksSharing,
  commonHashes,
  compare,
  countParts,
  currentKey,
  partsOfDevices,
  type HwValue,
} from "./hardware";
import { cursorValues, foldSql, pageOf, parsePage, searchWords, type CursorType } from "./paging";
import { HttpError, ULID_RE, auditStmt, bad, json, parseUlid, readJson, ulid } from "./util";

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
  known: number;
  hardware_state: string | null;
}

const BLOCKED = "EXISTS (SELECT 1 FROM hardware_blocks b WHERE b.device_id = d.id)";
/** Whether the computer has parts that can be compared now; `key` is the placeholder of the current key id ('' = none). */
const known = (key: string) =>
  `(CASE WHEN ${key} = '' THEN COALESCE(d.hardware_state, '') = 'known' ELSE EXISTS (SELECT 1 FROM device_hardware h WHERE h.device_id = d.id AND h.key_id = ${key}) END)`;
const columns = (key: string) =>
  `d.id AS id, d.name AS name, d.account_id AS account_id, a.name AS account_name,
   (SELECT json_group_array(email) FROM identities i WHERE i.account_id = d.account_id) AS emails,
   d.agent_version AS agent_version, d.last_seen_at AS last_seen_at, d.created_at AS created_at, d.revoked_at AS revoked_at,
   ${BLOCKED} AS blocked, ${known(key)} AS known, d.hardware_state AS hardware_state`;
const FROM = "FROM devices d LEFT JOIN accounts a ON a.id = d.account_id";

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
  const state = param("state", ["connected", "revoked", "blocked", "stale"]);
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

  const [rCount, rRows, rAll, rVersions, rStale] = await env.DB.batch([
    count,
    rows,
    env.DB.prepare(
      `SELECT COUNT(*) AS n, COUNT(CASE WHEN ${BLOCKED} THEN 1 END) AS blocked,
              COUNT(CASE WHEN d.revoked_at IS NULL AND NOT ${known("?1")} THEN 1 END) AS without_hardware FROM devices d`,
    ).bind(cur.keyId),
    env.DB.prepare("SELECT DISTINCT agent_version AS version FROM devices WHERE agent_version IS NOT NULL ORDER BY agent_version DESC LIMIT 100"),
    // blocks made under another SETTINGS_KEY match nobody
    env.DB.prepare("SELECT COUNT(*) AS n FROM hardware_blocks WHERE ?1 != '' AND key_id != ?1").bind(cur.keyId),
  ]);
  const paged = pageOf((rRows?.results ?? []) as unknown as (DeviceRow & Record<string, string | number>)[], page.limit, (r) => sort.keys.map((_, i) => r["k" + i]!));

  const parts = await partsOfDevices(env, paged.rows.map((r) => r.id), cur.keyId);
  const hashes = [...new Set([...parts.values()].flat().map((v) => v.hash))];
  const blocks = await blocksSharing(env, hashes, cur.keyId);
  const ignore = blocks.length ? await commonHashes(env, hashes) : new Set<string>();
  return json({
    devices: paged.rows.map((r) => {
      const mine = parts.get(r.id) ?? [];
      return {
        ...shape(r),
        matches_block: blocks.some((b) => b.device_id !== r.id && compare(mine, b.values, ignore).match),
        own_account: !!caller.accountId && r.account_id === caller.accountId,
        own_computer: r.id === caller.deviceId,
      };
    }),
    next_cursor: paged.next_cursor,
    total: (rCount?.results[0] as { n: number }).n,
    counts: rAll?.results[0] as { n: number; blocked: number; without_hardware: number },
    versions: (rVersions?.results ?? []).map((r) => (r as { version: string }).version),
    blocking: cur.blocking,
    stale_blocks: (rStale?.results[0] as { n: number }).n,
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
  if (!values.length) return { list: [], ignore: new Set<string>(), values: new Map<string, HwValue[]>() };
  const hashes = values.map((v) => v.hash);
  const ignore = await commonHashes(env, hashes);
  const telling = JSON.stringify(hashes.filter((h) => !ignore.has(h)));
  const { results: found } = await env.DB.prepare(
    `SELECT device_id AS id FROM device_hardware WHERE hash IN (SELECT value FROM json_each(?1)) AND key_id = ?2 AND device_id != ?3
     UNION SELECT b.device_id FROM hardware_blocks b JOIN hardware_block_parts p ON p.block_id = b.id
            WHERE p.hash IN (SELECT value FROM json_each(?1)) AND b.key_id = ?2 AND b.device_id != ?3
     LIMIT ${MAX_SAME}`,
  )
    .bind(telling, key, did)
    .all<{ id: string }>();
  const ids = found.map((r) => r.id);
  if (!ids.length) return { list: [], ignore, values: new Map<string, HwValue[]>() };
  const [theirs, rows] = await Promise.all([
    valuesOf(env, ids, key),
    env.DB.prepare(`SELECT ${columns("?2")} ${FROM} WHERE d.id IN (SELECT value FROM json_each(?1))`).bind(JSON.stringify(ids), key).all<DeviceRow>(),
  ]);
  const list = rows.results
    .map((r) => ({ r, m: compare(values, theirs.get(r.id) ?? [], ignore) }))
    .filter((x) => x.m.shared > 0)
    .sort((a, b) => b.m.shared - a.m.shared || (a.r.id < b.r.id ? 1 : -1))
    .map(({ r, m }) => ({ ...shape(r), ...m }));
  return { list, ignore, values: theirs };
}

/** GET .../devices/:did */
export async function deviceDetail(env: Env, did: string, caller: Caller): Promise<Response> {
  const cur = await currentKey(env);
  const row = await deviceRow(env, did, cur.keyId);
  const values = (await valuesOf(env, [did], cur.keyId)).get(did) ?? [];
  const [same, blocks, [rBlock, rProfiles, rAudit]] = await Promise.all([
    sameHardware(env, did, values, cur.keyId),
    blocksSharing(env, values.map((v) => v.hash), cur.keyId),
    env.DB.batch([
      env.DB.prepare("SELECT blocked_at AS at, blocked_by AS by, reason, key_id FROM hardware_blocks WHERE device_id = ?1").bind(did),
      env.DB.prepare(
        `SELECT DISTINCT p.name AS name, v.family AS family, v.local_name AS local_name FROM device_variants v
           JOIN profiles p ON p.id = v.profile_id WHERE v.device_id = ?1 AND p.deleted_at IS NULL ORDER BY p.name LIMIT 100`,
      ).bind(did),
      env.DB.prepare("SELECT at, actor_email AS actor, action FROM audit_log WHERE target = ?1 ORDER BY id DESC LIMIT 20").bind(did),
    ]),
  ]);
  const block = rBlock?.results[0] as { at: number; by: string; reason: string | null; key_id: string } | undefined;
  const others = blocks.filter((b) => b.device_id !== did && compare(values, b.values, same.ignore).match).map((b) => b.device_id);
  const names = others.length
    ? (await env.DB.prepare("SELECT id, name FROM devices WHERE id IN (SELECT value FROM json_each(?1))").bind(JSON.stringify(others)).all<{ id: string; name: string }>()).results
    : [];
  const can = blockable(values, same.ignore);
  return json({
    ...shape(row),
    matches_block: others.length > 0,
    own_account: !!caller.accountId && row.account_id === caller.accountId,
    own_computer: did === caller.deviceId,
    parts: countParts(values),
    parts_telling: compare(values, values, same.ignore).of,
    blockable: cur.blocking !== "ok" ? cur.blocking : can,
    blocking: cur.blocking,
    same: same.list,
    block: block ? { at: block.at, by: block.by, reason: block.reason, stale: cur.keyId !== "" && block.key_id !== cur.keyId } : null,
    block_matches: names,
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
 * share hardware with it), and revokes them all, in one transaction.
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
  const targets = [row.id, ...extra.filter((s) => !s.blocked).map((s) => s.id)];
  const accounts = [row.account_id, ...extra.filter((s) => !s.blocked).map((s) => s.account.id)];
  // nobody cuts off the computer they are working on without having been told
  if (caller.deviceId) {
    const own = (await partsOfDevices(env, [caller.deviceId], cur.keyId)).get(caller.deviceId) ?? [];
    if (targets.includes(caller.deviceId) || compare(values, own, same.ignore).match) throw new HttpError(409, "own_computer");
  } else if (body.confirm_own !== true && accounts.includes(caller.accountId ?? "-")) {
    throw new HttpError(409, "own_computer");
  }

  const now = Date.now();
  const stmts: D1PreparedStatement[] = [];
  for (const id of targets) {
    const blockId = ulid(now);
    stmts.push(
      env.DB.prepare(
        `INSERT OR IGNORE INTO hardware_blocks (id, device_id, account_id, key_id, reason, blocked_by, blocked_at)
         SELECT ?1, id, account_id, ?3, ?4, ?5, ?6 FROM devices WHERE id = ?2`,
      ).bind(blockId, id, cur.keyId, reason.trim() || null, actor.label, now),
      env.DB.prepare(
        `INSERT OR IGNORE INTO hardware_block_parts (block_id, part, kind, hash)
         SELECT ?1, part, kind, hash FROM device_hardware WHERE device_id = ?2 AND key_id = ?3 AND EXISTS (SELECT 1 FROM hardware_blocks WHERE id = ?1)`,
      ).bind(blockId, id, cur.keyId),
      env.DB.prepare("UPDATE devices SET revoked_at = ?1 WHERE id = ?2 AND revoked_at IS NULL").bind(now, id),
      env.DB.prepare("DELETE FROM access_tokens WHERE device_id = ?1").bind(id),
      env.DB.prepare("DELETE FROM refresh_tokens WHERE device_id = ?1").bind(id),
      auditStmt(env, actor.label, "device.block", id, { with: id === did ? undefined : did }),
    );
  }
  await env.DB.batch(stmts);
  return json({ ok: true, blocked: targets });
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
  await env.DB.batch(
    ids.flatMap((id) => [
      env.DB.prepare("DELETE FROM hardware_block_parts WHERE block_id IN (SELECT id FROM hardware_blocks WHERE device_id = ?1)").bind(id),
      env.DB.prepare("DELETE FROM hardware_blocks WHERE device_id = ?1").bind(id),
      auditStmt(env, actor.label, "device.unblock", id),
    ]),
  );
  // what would still refuse this computer
  const hashes = values.map((v) => v.hash);
  const blocks = await blocksSharing(env, hashes, cur.keyId);
  const ignore = blocks.length ? await commonHashes(env, hashes) : new Set<string>();
  const still = blocks.filter((b) => compare(values, b.values, ignore).match).map((b) => b.device_id);
  const names = still.length
    ? (await env.DB.prepare("SELECT id, name FROM devices WHERE id IN (SELECT value FROM json_each(?1))").bind(JSON.stringify(still)).all<{ id: string; name: string }>()).results
    : [];
  return json({ ok: true, unblocked: ids, still_blocked_by: names });
}

export async function adminRevokeDevice(env: Env, actor: Actor, did: string): Promise<Response> {
  parseUlid(did);
  const acc = await env.DB.prepare("SELECT account_id FROM devices WHERE id = ?1").bind(did).first<{ account_id: string | null }>();
  if (!acc || !(await revokeDevice(env, did))) throw new HttpError(404, "device_not_found");
  await auditStmt(env, actor.label, "device.revoke", did, { account_id: acc.account_id, by_admin: true }).run();
  return json({ ok: true });
}
