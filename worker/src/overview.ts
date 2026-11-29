import type { DeviceCtx } from "./auth";
import {
  HttpError,
  LAYERS,
  bad,
  json,
  parseLayer,
  parseUlid,
  validName,
} from "./util";

const MAX_VARIANTS = 200;
const FAMILIES = ["firefox", "waterfox"];

function optTime(v: unknown, code: string): number | null {
  if (v === null || v === undefined) return null;
  if (typeof v !== "number" || !Number.isSafeInteger(v) || v < 0 || v > 4_102_444_800_000) bad(code);
  return v;
}

/** Device route PUT /api/devices/me/variants: replaces the device's reported variants (metadata only). */
export async function putVariants(req: Request, env: Env, dev: DeviceCtx): Promise<Response> {
  let list: unknown;
  const ct = req.headers.get("content-type") ?? "";
  if (!/^application\/json\s*(;|$)/i.test(ct)) bad("unsupported_media_type", 415);
  try {
    list = JSON.parse(await req.text());
  } catch {
    bad("invalid_json");
  }
  if (!Array.isArray(list) || list.length > MAX_VARIANTS) bad("invalid_variants");
  const now = Date.now();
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
  await env.DB.batch(stmts);
  return json({ ok: true, count: list.length });
}

interface LayerInfo {
  head: string | null;
  last_commit_at: number | null;
  size: number | null;
  commits: number;
}

/** Profiles with per-layer head info, devices with their reported variants. Metadata only. */
export async function overview(env: Env, admin: boolean): Promise<Response> {
  const now = Date.now();
  const { results: profs } = await env.DB.prepare(
    `SELECT id, name, created_at, deleted_at FROM profiles ${admin ? "" : "WHERE deleted_at IS NULL"} ORDER BY created_at LIMIT 1000`,
  ).all<{ id: string; name: string; created_at: number; deleted_at: number | null }>();
  const { results: heads } = await env.DB.prepare(
    `SELECT h.profile_id AS profile_id, h.layer AS layer, h.snapshot_id AS head, s.created_at AS created_at, s.size AS size, h.updated_at AS updated_at
       FROM layer_heads h LEFT JOIN snapshots s ON s.id = h.snapshot_id LIMIT 5000`,
  ).all<{ profile_id: string; layer: string; head: string; created_at: number | null; size: number | null; updated_at: number }>();
  const { results: counts } = await env.DB.prepare(
    "SELECT profile_id, layer, COUNT(*) AS n FROM snapshots GROUP BY profile_id, layer LIMIT 5000",
  ).all<{ profile_id: string; layer: string; n: number }>();
  const layers = new Map<string, Record<string, LayerInfo>>();
  const slot = (pid: string) => {
    let m = layers.get(pid);
    if (!m) {
      m = {};
      for (const l of LAYERS) m[l] = { head: null, last_commit_at: null, size: null, commits: 0 };
      layers.set(pid, m);
    }
    return m;
  };
  for (const h of heads) {
    const li = slot(h.profile_id)[h.layer];
    if (li) Object.assign(li, { head: h.head, last_commit_at: h.created_at ?? h.updated_at, size: h.size });
  }
  for (const c of counts) {
    const li = slot(c.profile_id)[c.layer];
    if (li) li.commits = c.n;
  }

  const { results: devs } = await env.DB.prepare(
    `SELECT id, name, created_at, last_seen_at, revoked_at, (wrapped_key IS NOT NULL) AS has_wrapped_key
       FROM devices ${admin ? "" : "WHERE revoked_at IS NULL"} ORDER BY created_at DESC LIMIT 500`,
  ).all<{ id: string; name: string; created_at: number; last_seen_at: number | null; revoked_at: number | null; has_wrapped_key: number }>();
  const { results: vars } = await env.DB.prepare(
    `SELECT device_id, profile_id, family, local_name, last_push_at, last_apply_at, pending_remote, in_use, guard, conflicts, reported_at
       FROM device_variants LIMIT 5000`,
  ).all<Record<string, any>>();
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

  const out: Record<string, unknown> = {
    now,
    profiles: profs.map((p) => ({
      id: p.id,
      name: p.name,
      created_at: p.created_at,
      deleted_at: admin ? p.deleted_at : null,
      layers: slot(p.id),
    })),
    devices: devs.map((d) => ({
      id: d.id,
      name: d.name,
      created_at: d.created_at,
      last_seen_at: d.last_seen_at,
      revoked_at: d.revoked_at,
      has_wrapped_key: d.has_wrapped_key === 1,
      variants: byDev.get(d.id) ?? [],
    })),
  };
  if (admin) {
    const { results } = await env.DB.prepare(
      `SELECT user_code, name, pubkey, created_at, expires_at FROM enrollments
        WHERE status = 'pending' AND expires_at > ?1 ORDER BY created_at DESC LIMIT 100`,
    )
      .bind(now)
      .all();
    out.enrollments = results;
  }
  return json(out);
}

/** Approved, non-revoked devices that hold no wrapped master key yet (the caller excluded). */
export async function awaitingKey(env: Env, dev: DeviceCtx): Promise<Response> {
  const { results } = await env.DB.prepare(
    `SELECT id, name, pubkey, created_at AS approved_at FROM devices
      WHERE revoked_at IS NULL AND wrapped_key IS NULL AND id != ?1 ORDER BY created_at DESC LIMIT 100`,
  )
    .bind(dev.id)
    .all();
  return json({ devices: results });
}

const SNAP_PAGE_COLS =
  "s.id AS id, s.profile_id AS profile_id, s.layer AS layer, s.parent_id AS parent_id, s.merge_parent_id AS merge_parent_id, s.device_id AS device_id, d.name AS device_name, s.created_at AS created_at, s.size AS size";

/** Snapshot history of one layer, newest first, paged with ?before=<snapshot id>&limit=. */
export async function snapshotPage(env: Env, pid: string, layerRaw: string, url: URL, withManifest: boolean): Promise<Response> {
  parseUlid(pid);
  const layer = parseLayer(layerRaw);
  const exists = await env.DB.prepare("SELECT 1 AS x FROM profiles WHERE id = ?1" + (withManifest ? " AND deleted_at IS NULL" : "")).bind(pid).first();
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
        AND (?3 IS NULL OR (s.created_at, s.id) < (SELECT created_at, id FROM snapshots WHERE id = ?3))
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
