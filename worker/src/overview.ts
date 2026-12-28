import type { DeviceCtx } from "./auth";
import { getUsage } from "./quota";
import { HEALTH_COLUMNS, healthOf } from "./health";
import { resolveLatest } from "./agent";
import { agentTooOld, effectiveTarget } from "./target";
import { fullBy } from "./retention";
import { growthPerDay } from "./usageDaily";
import {
  HttpError,
  LAYERS,
  agentKnowsChromium,
  bad,
  json,
  readBody,
  parseLayer,
  parseUlid,
  validName,
} from "./util";

const MAX_VARIANTS = 200;
const MAX_VARIANTS_BODY = 256 * 1024; // 200 variants are about 80 KB
const FAMILIES = ["firefox", "waterfox", "chromium", "chrome", "brave", "vivaldi", "edge", "opera", "operagx"];

function optTime(v: unknown, code: string): number | null {
  if (v === null || v === undefined) return null;
  if (typeof v !== "number" || !Number.isSafeInteger(v) || v < 0 || v > 4_102_444_800_000) bad(code);
  return v;
}

/** Device route PUT /api/devices/me/variants: replaces the device's reported variants (metadata only). */
/** A reported folder or base of a profile is a sign of its key, kept after the report changes (DESIGN section 93). */
const signStmt = (env: Env, table: "device_variants" | "device_bases", deviceId: string) =>
  env.DB.prepare(`INSERT OR IGNORE INTO key_signs (key_id, device_id) SELECT p.key_id, ?1 FROM ${table} r JOIN profiles p ON p.id = r.profile_id WHERE r.device_id = ?1 AND p.key_id IS NOT NULL`).bind(deviceId);

export async function putVariants(req: Request, env: Env, dev: DeviceCtx): Promise<Response> {
  let list: unknown;
  const ct = req.headers.get("content-type") ?? "";
  if (!/^application\/json\s*(;|$)/i.test(ct)) bad("unsupported_media_type", 415);
  try {
    list = JSON.parse(new TextDecoder("utf-8", { fatal: true, ignoreBOM: false }).decode(await readBody(req, MAX_VARIANTS_BODY)));
  } catch (e) {
    if (e instanceof HttpError) throw e; // payload_too_large
    bad("invalid_json");
  }
  if (!Array.isArray(list) || list.length > MAX_VARIANTS) bad("invalid_variants");
  const now = Date.now();
  // profile ids of other accounts (or unknown ones) are ignored: the rows would only ever be read back in this account
  const own = new Set(
    (await env.DB.prepare("SELECT id FROM profiles WHERE account_id = ?1").bind(dev.accountId).all<{ id: string }>()).results.map((r) => r.id),
  );
  let accepted = 0;
  const stmts: D1PreparedStatement[] = [env.DB.prepare("DELETE FROM device_variants WHERE device_id = ?1").bind(dev.id)];
  const seen = new Set<string>();
  for (const raw of list) {
    if (typeof raw !== "object" || raw === null || Array.isArray(raw)) bad("invalid_variants");
    const v = raw as Record<string, unknown>;
    const pid = parseUlid(v.profile_id as string, "invalid_profile_id");
    if (typeof v.family !== "string" || !FAMILIES.includes(v.family)) bad("invalid_family");
    const name = validName(v.local_name, 100);
    const key = `${pid}|${v.family}|${name}`;
    if (seen.has(key)) bad("duplicate_variant");
    seen.add(key);
    if (!own.has(pid)) continue;
    accepted++;
    const push = optTime(v.last_push_at, "invalid_last_push_at");
    const apply = optTime(v.last_apply_at, "invalid_last_apply_at");
    const pending = v.pending_remote;
    if (typeof pending !== "boolean" && pending !== undefined) bad("invalid_pending_remote");
    const inUse = v.in_use;
    if (typeof inUse !== "boolean" && inUse !== undefined) bad("invalid_in_use");
    const conflicts = v.conflicts ?? 0;
    if (typeof conflicts !== "number" || !Number.isSafeInteger(conflicts) || conflicts < 0 || conflicts > 100000) bad("invalid_conflicts");
    let guard: string | null = null;
    if (v.guard !== null && v.guard !== undefined) {
      const g = v.guard as Record<string, unknown>;
      if (typeof g !== "object" || Array.isArray(g)) bad("invalid_guard");
      if (typeof g.flagged !== "boolean") bad("invalid_guard");
      if (g.opened_by !== undefined && g.opened_by !== null && (typeof g.opened_by !== "string" || !FAMILIES.includes(g.opened_by))) bad("invalid_guard");
      if (g.restored !== undefined && typeof g.restored !== "boolean") bad("invalid_guard");
      guard = JSON.stringify({ flagged: g.flagged, opened_by: g.opened_by ?? null, restored: g.restored === true });
    }
    stmts.push(
      env.DB.prepare(
        `INSERT INTO device_variants (device_id, profile_id, family, local_name, last_push_at, last_apply_at, pending_remote, in_use, guard, conflicts, reported_at)
         VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11)`,
      ).bind(dev.id, pid, v.family, name, push, apply, pending ? 1 : 0, inUse ? 1 : 0, guard, conflicts, now),
    );
  }
  stmts.push(signStmt(env, "device_variants", dev.id));
  // A computer connected again is a new record here, and what the old one reported would stand for ever (its conflicts
  // too). The old record is one of the same name that has not been heard from since this one was made. Only reports go:
  // should that computer still exist, its next report brings them back.
  stmts.push(
    env.DB.prepare(
      `DELETE FROM device_variants WHERE device_id IN
         (SELECT o.id FROM devices o JOIN devices n ON n.id = ?1
           WHERE o.account_id = n.account_id AND o.id <> n.id AND o.name = n.name AND COALESCE(o.last_seen_at, o.created_at) < n.created_at)`,
    ).bind(dev.id),
  );
  await env.DB.batch(stmts);
  return json({ ok: true, count: accepted });
}

const MAX_BASES = 500;
const MAX_BASES_BODY = 256 * 1024; // 500 entries are about 70 KB

/**
 * Device route PUT /api/bases: body {"bases":[{"profile_id","layer","snapshot_id"}]}. Replaces the device's whole set of
 * reported bases (what it last synced, per profile and layer; the same layer may appear with different snapshots). Retention never prunes a snapshot a non-revoked device
 * reports (DESIGN section 34). Malformed entries (bad id, unknown layer, duplicate entry, more than 500) are 400; well
 * formed entries that name a profile of another account, or a snapshot that does not exist in that profile and layer,
 * are skipped silently. The answer says how many were stored.
 */
export async function putBases(req: Request, env: Env, dev: DeviceCtx): Promise<Response> {
  const ct = req.headers.get("content-type") ?? "";
  if (!/^application\/json\s*(;|$)/i.test(ct)) bad("unsupported_media_type", 415);
  let body: unknown;
  try {
    body = JSON.parse(new TextDecoder("utf-8", { fatal: true, ignoreBOM: false }).decode(await readBody(req, MAX_BASES_BODY)));
  } catch (e) {
    if (e instanceof HttpError) throw e;
    bad("invalid_json");
  }
  const list = (body as { bases?: unknown } | null)?.bases;
  if (!Array.isArray(list) || list.length > MAX_BASES) bad("invalid_bases");
  const entries: { pid: string; layer: string; sid: string }[] = [];
  const seen = new Set<string>();
  for (const raw of list) {
    if (typeof raw !== "object" || raw === null || Array.isArray(raw)) bad("invalid_bases");
    const v = raw as Record<string, unknown>;
    const pid = parseUlid(v.profile_id as string, "invalid_profile_id");
    const layer = parseLayer(v.layer as string);
    const sid = parseUlid(v.snapshot_id as string, "invalid_snapshot_id");
    const key = pid + "|" + layer + "|" + sid;
    if (seen.has(key)) bad("duplicate_base");
    seen.add(key);
    entries.push({ pid, layer, sid });
  }
  const now = Date.now();
  const stmts: D1PreparedStatement[] = [env.DB.prepare("DELETE FROM device_bases WHERE device_id = ?1").bind(dev.id)];
  for (const e of entries) {
    // one statement per entry checks everything: a profile of this account, a snapshot of that profile and layer
    stmts.push(
      env.DB.prepare(
        `INSERT INTO device_bases (device_id, profile_id, layer, snapshot_id, reported_at)
         SELECT ?1, ?2, ?3, s.id, ?5 FROM snapshots s JOIN profiles p ON p.id = s.profile_id
          WHERE s.id = ?4 AND s.profile_id = ?2 AND s.layer = ?3 AND p.account_id = ?6`,
      ).bind(dev.id, e.pid, e.layer, e.sid, now, dev.accountId),
    );
  }
  stmts.push(signStmt(env, "device_bases", dev.id));
  const res = await env.DB.batch(stmts);
  let stored = 0;
  for (let i = 1; i < res.length - 1; i++) stored += res[i]!.meta.changes ?? 0;
  return json({ ok: true, count: stored });
}

interface LayerInfo {
  head: string | null;
  last_commit_at: number | null;
  /** device that made the head commit (server-side record) */
  last_commit_device_id: string | null;
  last_commit_device: string | null;
  size: number | null;
  commits: number;
}

/**
 * Profiles with per-layer head info, devices with their reported variants, all inside one account. Metadata only.
 * `full` (the GUI) also lists deleted profiles and revoked devices; the device view hides them.
 */
export async function overview(env: Env, accountId: string, full: boolean, agentVersion?: string | null): Promise<Response> {
  const now = Date.now();
  // One round trip for every account query (PF-12): D1 runs a batch in order, in one transaction.
  const q = [
    env.DB.prepare(
    `SELECT id, name, key_id, created_at, deleted_at, family FROM profiles
      WHERE account_id = ?1 ${full ? "" : "AND deleted_at IS NULL"} ORDER BY created_at LIMIT 1000`,
  )
    .bind(accountId),
    env.DB.prepare(
    `SELECT h.profile_id AS profile_id, h.layer AS layer, h.snapshot_id AS head, s.created_at AS created_at, s.size AS size, h.updated_at AS updated_at,
            s.device_id AS device_id, CASE WHEN d.id IS NULL AND s.device_id IS NOT NULL THEN 'a removed computer' ELSE d.name END AS device_name
       FROM layer_heads h JOIN profiles p ON p.id = h.profile_id AND p.account_id = ?1
       LEFT JOIN snapshots s ON s.id = h.snapshot_id
       LEFT JOIN devices d ON d.id = s.device_id LIMIT 5000`,
  )
    .bind(accountId),
    env.DB.prepare(
    `SELECT s.profile_id AS profile_id, s.layer AS layer, COUNT(*) AS n
       FROM snapshots s JOIN profiles p ON p.id = s.profile_id AND p.account_id = ?1
      GROUP BY s.profile_id, s.layer LIMIT 5000`,
  )
    .bind(accountId),
    env.DB.prepare(
    `SELECT id, name, pubkey, created_at, last_seen_at, last_sync_at, revoked_at, agent_version, agent_version_at, keys_reported_at,
            EXISTS (SELECT 1 FROM hardware_blocks b WHERE b.device_id = devices.id) AS blocked, agent_os, ${HEALTH_COLUMNS} FROM devices
      WHERE account_id = ?1 ${full ? "" : "AND revoked_at IS NULL"} ORDER BY created_at DESC LIMIT 500`,
  )
    .bind(accountId),
    env.DB.prepare(
    "SELECT dk.device_id AS device_id, dk.key_id AS key_id FROM device_keys dk JOIN devices d ON d.id = dk.device_id WHERE d.account_id = ?1 LIMIT 5000",
  )
    .bind(accountId),
    env.DB.prepare(
    `SELECT v.device_id AS device_id, v.profile_id AS profile_id, v.family AS family, v.local_name AS local_name,
            v.last_push_at AS last_push_at, v.last_apply_at AS last_apply_at, v.pending_remote AS pending_remote,
            v.in_use AS in_use, v.guard AS guard, v.conflicts AS conflicts, v.reported_at AS reported_at
       FROM device_variants v JOIN devices d ON d.id = v.device_id WHERE d.account_id = ?1 LIMIT 5000`,
  )
    .bind(accountId),
    env.DB.prepare("SELECT id, name, primary_key_id, sync_requested_at, push_every_min, poll_every_min, sync_paused, auto_update, update_channel FROM accounts WHERE id = ?1").bind(accountId),
    env.DB.prepare("SELECT key_id FROM account_keys WHERE account_id = ?1 ORDER BY key_id").bind(accountId),
    // which computers have shown that they have a key themselves (DESIGN section 93): a wrapped copy sent to them says nothing
    env.DB.prepare(
    "SELECT g.device_id AS device_id, g.key_id AS key_id FROM key_signs g JOIN devices d ON d.id = g.device_id WHERE d.account_id = ?1 AND d.revoked_at IS NULL LIMIT 5000",
  )
    .bind(accountId),
  ];
  // the usage figures read other tables: run them next to the batch, not after it
  const [[rProfs, rHeads, rCounts, rDevs, rDkeys, rVars, rAcc, rAkeys, rSigns], usageNow, growth] = await Promise.all([env.DB.batch(q), getUsage(env, accountId, now), growthPerDay(env, now, accountId)]);
  // a device that does not know the Chromium family does not see those profiles (agentVersion undefined = the web app)
  const hidden = new Set<string>();
  const profs0 = (rProfs?.results ?? []) as { id: string; name: string; key_id: string | null; created_at: number; deleted_at: number | null; family: string | null }[];
  const hideChromium = agentVersion !== undefined && !agentKnowsChromium(agentVersion);
  for (const p of profs0) if (hideChromium && p.family === "chromium") hidden.add(p.id);
  const profs = profs0.filter((p) => !hidden.has(p.id));
  const heads = ((rHeads?.results ?? []) as { profile_id: string; layer: string; head: string; created_at: number | null; size: number | null; updated_at: number; device_id: string | null; device_name: string | null }[]).filter((h) => !hidden.has(h.profile_id));
  const counts = ((rCounts?.results ?? []) as { profile_id: string; layer: string; n: number }[]).filter((c) => !hidden.has(c.profile_id));
  const devs = (rDevs?.results ?? []) as { id: string; name: string; pubkey: string; created_at: number; last_seen_at: number | null; last_sync_at: number | null; revoked_at: number | null; agent_version: string | null; agent_version_at: number | null; keys_reported_at: number | null; blocked: number; health: string | null; health_at: number | null; health_version: string | null; agent_os: string | null }[];
  const dkeys = (rDkeys?.results ?? []) as { device_id: string; key_id: string }[];
  const vars = ((rVars?.results ?? []) as Record<string, any>[]).filter((v) => !hidden.has(v.profile_id as string));
  const akeys = (rAkeys?.results ?? []) as { key_id: string }[];
  const layers = new Map<string, Record<string, LayerInfo>>();
  const slot = (pid: string) => {
    let m = layers.get(pid);
    if (!m) {
      m = {};
      for (const l of LAYERS) m[l] = { head: null, last_commit_at: null, last_commit_device_id: null, last_commit_device: null, size: null, commits: 0 };
      layers.set(pid, m);
    }
    return m;
  };
  for (const h of heads) {
    const li = slot(h.profile_id)[h.layer];
    if (li) Object.assign(li, { head: h.head, last_commit_at: h.created_at ?? h.updated_at, last_commit_device_id: h.device_id, last_commit_device: h.device_name, size: h.size });
  }
  for (const c of counts) {
    const li = slot(c.profile_id)[c.layer];
    if (li) li.commits = c.n;
  }

  const keysByDev = new Map<string, string[]>();
  for (const k of dkeys) keysByDev.set(k.device_id, [...(keysByDev.get(k.device_id) ?? []), k.key_id]);
  const signsByDev = new Map<string, string[]>();
  for (const k of (rSigns?.results ?? []) as { device_id: string; key_id: string }[]) signsByDev.set(k.device_id, [...(signsByDev.get(k.device_id) ?? []), k.key_id]);
  const byDev = new Map<string, unknown[]>();
  for (const v of vars) {
    let g: unknown = null;
    if (v.guard) {
      try {
        g = JSON.parse(v.guard as string);
      } catch {
        g = null;
      }
    }
    const row = {
      profile_id: v.profile_id,
      family: v.family,
      local_name: v.local_name,
      last_push_at: v.last_push_at,
      last_apply_at: v.last_apply_at,
      pending_remote: v.pending_remote === 1,
      in_use: v.in_use === 1,
      guard: g,
      conflicts: v.conflicts,
      reported_at: v.reported_at,
    };
    const arr = byDev.get(v.device_id as string) ?? [];
    arr.push(row);
    byDev.set(v.device_id as string, arr);
  }

  const acc = rAcc?.results[0] as
    | {
        id: string;
        name: string;
        primary_key_id: string | null;
        sync_requested_at: number | null;
        push_every_min: number | null;
        poll_every_min: number | null;
        sync_paused: number;
        auto_update: number | null;
        update_channel: string | null;
      }
    | undefined;
  // the minimum agent version for uploads on this account's channel (DESIGN section 58); a computer below it is shown as too old
  let commitFloor: string | null = null;
  let windowsFloor: string | null = null;
  let legacyServed: string | null = null; // what a computer that reports no version is served as its update
  try {
    const ch = acc?.update_channel === "main" || acc?.update_channel === "beta" ? acc.update_channel : null;
    commitFloor = (await effectiveTarget(env, ch)).commit_floor;
    windowsFloor = (await effectiveTarget(env, ch, "windows")).commit_floor;
    // a computer that reports no version sends no channel header: it is served the server's channel
    legacyServed = (await resolveLatest(env, "foxsync-agent/0", null)).target?.version ?? null;
  } catch {
    /* no release data: no floor */
  }

  // the account's own growth trend (last 14 daily points) and the day its storage limit would be reached; only this account's rows are read
  const perDay = growth.get(accountId) ?? 0;
  const usage = {
    ...usageNow,
    growth_bytes_per_day: Math.round(perDay),
    full_by: fullBy(usageNow.storage_bytes_used, usageNow.storage_bytes_limit, perDay, now),
  };
  return json({
    now,
    commit_floor: commitFloor,
    account: acc
      ? {
          usage,
          id: acc.id,
          name: acc.name,
          primary_key_id: acc.primary_key_id,
          sync_requested_at: acc.sync_requested_at,
          sync_settings: { push_every_min: acc.push_every_min, poll_every_min: acc.poll_every_min, paused: acc.sync_paused === 1, auto_update: acc.auto_update === null ? null : acc.auto_update === 1 },
          key_ids: akeys.map((k) => k.key_id),
        }
      : null,
    profiles: profs.map((p) => ({
      id: p.id,
      name: p.name,
      key_id: p.key_id,
      created_at: p.created_at,
      deleted_at: full ? p.deleted_at : null,
      family: p.family ?? "gecko",
      layers: slot(p.id),
    })),
    devices: devs.map((d) => {
      const key_ids = keysByDev.get(d.id) ?? [];
      return {
        id: d.id,
        name: d.name,
        pubkey: d.pubkey,
        created_at: d.created_at,
        last_seen_at: d.last_seen_at,
        last_sync_at: d.last_sync_at,
        revoked_at: d.revoked_at,
        agent_version: d.agent_version,
        agent_version_at: d.agent_version_at,
        blocked: d.blocked === 1,
        health: healthOf(d),
        // a computer whose system is not known yet is held to the lower of the two: never told to update wrongly
        too_old_to_sync: d.revoked_at === null && (d.agent_os === "windows" ? [windowsFloor] : d.agent_os === "linux" ? [commitFloor] : [commitFloor, windowsFloor]).every((f) => agentTooOld(d.agent_version, f, legacyServed)),
        key_ids,
        has_wrapped_key: key_ids.length > 0,
        // null: it never said which keys it holds (an older program, or 0 after accounts were merged)
        keys_reported_at: d.keys_reported_at || null,
        proven_key_ids: signsByDev.get(d.id) ?? [],
        variants: byDev.get(d.id) ?? [],
      };
    }),
  });
}

/** Approved, non-revoked devices of the caller's account that lack at least one account key (the caller excluded). */
export async function awaitingKey(env: Env, dev: DeviceCtx): Promise<Response> {
  const { results } = await env.DB.prepare(
    `SELECT d.id AS id, d.name AS name, d.pubkey AS pubkey, d.created_at AS approved_at,
            (SELECT json_group_array(k.key_id) FROM account_keys k
              WHERE k.account_id = d.account_id
                AND NOT EXISTS (SELECT 1 FROM device_keys dk WHERE dk.device_id = d.id AND dk.key_id = k.key_id)) AS missing
       FROM devices d
      WHERE d.account_id = ?1 AND d.revoked_at IS NULL AND d.id != ?2
        AND EXISTS (SELECT 1 FROM account_keys k WHERE k.account_id = d.account_id
                     AND NOT EXISTS (SELECT 1 FROM device_keys dk WHERE dk.device_id = d.id AND dk.key_id = k.key_id))
      ORDER BY d.created_at DESC LIMIT 100`,
  )
    .bind(dev.accountId, dev.id)
    .all<{ id: string; name: string; pubkey: string; approved_at: number; missing: string }>();
  return json({
    devices: results.map((r) => ({ ...r, missing: JSON.parse(r.missing) as string[] })),
  });
}

const SNAP_PAGE_COLS =
  "s.id AS id, s.profile_id AS profile_id, s.layer AS layer, s.parent_id AS parent_id, s.merge_parent_id AS merge_parent_id, s.device_id AS device_id, CASE WHEN d.id IS NULL THEN 'a removed computer' ELSE d.name END AS device_name, s.created_at AS created_at, s.size AS size";

/** Snapshot history of one layer, newest first, paged with ?before=<snapshot id>&limit=. */
export async function snapshotPage(env: Env, accountId: string, pid: string, layerRaw: string, url: URL, withManifest: boolean): Promise<Response> {
  parseUlid(pid);
  const layer = parseLayer(layerRaw);
  const exists = await env.DB.prepare("SELECT 1 AS x FROM profiles WHERE id = ?1 AND account_id = ?2" + (withManifest ? " AND deleted_at IS NULL" : ""))
    .bind(pid, accountId)
    .first();
  if (!exists) throw new HttpError(404, "profile_not_found");
  const lim = url.searchParams.get("limit");
  let limit = 50;
  if (lim !== null) {
    if (!/^\d{1,3}$/.test(lim)) bad("invalid_limit");
    limit = Math.min(Math.max(parseInt(lim, 10), 1), 200);
  }
  const before = url.searchParams.get("before");
  let beforeId: string | null = null;
  if (before !== null && before !== "") beforeId = parseUlid(before, "invalid_before");
  const cols = SNAP_PAGE_COLS + (withManifest ? ", s.manifest_blob AS manifest_blob" : "");
  const { results } = await env.DB.prepare(
    `SELECT ${cols} FROM snapshots s LEFT JOIN devices d ON d.id = s.device_id
      WHERE s.profile_id = ?1 AND s.layer = ?2
        AND (?3 IS NULL OR (s.created_at, s.id) < (SELECT created_at, id FROM snapshots WHERE id = ?3 AND profile_id = ?1))
      ORDER BY s.created_at DESC, s.id DESC LIMIT ?4`,
  )
    .bind(pid, layer, beforeId, limit)
    .all<{ id: string }>();
  const head = await env.DB.prepare("SELECT snapshot_id FROM layer_heads WHERE profile_id = ?1 AND layer = ?2")
    .bind(pid, layer)
    .first<{ snapshot_id: string }>();
  return json({
    snapshots: results,
    head: head?.snapshot_id ?? null,
    next_before: results.length === limit ? results[results.length - 1]!.id : null,
  });
}
