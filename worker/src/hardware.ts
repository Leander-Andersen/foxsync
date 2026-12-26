// Recognising a computer an administrator blocked (0.13, DESIGN section 99).
//
// A computer reports hashes of its hardware values, grouped into parts (one card, one disk, the mainboard). The server
// stores HMAC(SETTINGS_KEY, hash) only, never what was sent, and no hash leaves it again: not in an answer, a log or an
// error. Two computers are the same when they share two parts that are not both disks.
import type { DeviceCtx } from "./auth";
import { hasSettingsKey, keyId, mac } from "./secretbox";
import { HEX64_RE, bad, HttpError, json, readJson, sha256hex } from "./util";

export const KINDS = ["nic", "disk", "disk-id", "board", "system-uuid"] as const;
export type Kind = (typeof KINDS)[number];
type Class = "nic" | "disk" | "board";
export const classOf = (k: Kind): Class => (k === "nic" ? "nic" : k === "disk" || k === "disk-id" ? "disk" : "board");

/** One stored value: the part it belongs to, what it is, and the server's HMAC of the client's hash. */
export interface HwValue {
  part: number;
  kind: Kind;
  hash: string;
}

export const MAX_PARTS = 12;
export const MAX_VALUES = 48;
/** A part seen in more than this many accounts identifies nobody (equal serials of a vendor, disks that are passed round). */
export const COMMON_ACCOUNTS = 3;

export type State = "known" | "virtual" | "none";
export interface Report {
  state: State;
  values: HwValue[];
}

const DEVICE_CODE_RE = /^fsd_[A-Za-z0-9_-]{43}$/;

/** Whether blocking can work at all on this server. */
export type Blocking = "ok" | "no_settings_key" | "invalid_settings_key";

export async function currentKey(env: Env): Promise<{ blocking: Blocking; keyId: string }> {
  if (!hasSettingsKey(env)) return { blocking: "no_settings_key", keyId: "" };
  try {
    return { blocking: "ok", keyId: await keyId(env, "hwid") };
  } catch {
    return { blocking: "invalid_settings_key", keyId: "" };
  }
}

/**
 * The salt the computers hash with: made once, kept in server_secrets. null when the server cannot use hardware ids
 * (no SETTINGS_KEY) and on any failure: nothing here may stop a computer from connecting.
 */
export async function hwSalt(env: Env): Promise<string | null> {
  try {
    if ((await currentKey(env)).blocking !== "ok") return null;
    const read = () => env.DB.prepare("SELECT value FROM server_secrets WHERE name = 'hw_salt'").first<{ value: string }>();
    let row = await read();
    if (!row) {
      const fresh = [...crypto.getRandomValues(new Uint8Array(32))].map((b) => b.toString(16).padStart(2, "0")).join("");
      await env.DB.prepare("INSERT OR IGNORE INTO server_secrets (name, value) VALUES ('hw_salt', ?1)").bind(fresh).run();
      row = await read();
    }
    return row?.value ?? null;
  } catch (e) {
    console.error("hardware salt failed", e instanceof Error ? e.name : typeof e);
    return null;
  }
}

/** What a computer sent, checked. Errors never repeat what was sent. */
export function parseReport(body: Record<string, unknown>): { virtual: boolean; values: HwValue[] } {
  const { virtual, parts } = body;
  if (typeof virtual !== "boolean") bad("invalid_hardware");
  if (!Array.isArray(parts) || parts.length > MAX_VALUES) bad("invalid_hardware");
  const values: HwValue[] = [];
  for (const p of parts as unknown[]) {
    if (typeof p !== "object" || p === null) bad("invalid_hardware");
    const { kind, part, hash } = p as Record<string, unknown>;
    if (typeof kind !== "string" || !(KINDS as readonly string[]).includes(kind)) bad("invalid_hardware");
    if (typeof part !== "number" || !Number.isInteger(part) || part < 0 || part > 63) bad("invalid_hardware");
    if (typeof hash !== "string" || !HEX64_RE.test(hash)) bad("invalid_hardware");
    values.push({ kind: kind as Kind, part: part as number, hash: hash as string });
  }
  // a virtual machine has no hardware of its own, whatever it sent with that
  const out = (virtual as boolean) ? [] : regroup(values);
  if (new Set(out.map((v) => v.part)).size > MAX_PARTS) bad("invalid_hardware");
  return { virtual: virtual as boolean, values: out };
}

/**
 * Parts as they count: values that share a part number are one part, so are equal values, and a computer has one
 * mainboard. A part number used for two classes is refused. The result is numbered from 0.
 */
export function regroup(values: HwValue[]): HwValue[] {
  const parent = new Map<string, string>();
  const find = (x: string): string => {
    const p = parent.get(x);
    if (p === undefined || p === x) return x;
    const r = find(p);
    parent.set(x, r);
    return r;
  };
  const union = (a: string, b: string) => parent.set(find(a), find(b));
  const classes = new Map<number, Class>();
  for (const v of values) {
    const c = classOf(v.kind);
    if ((classes.get(v.part) ?? c) !== c) bad("invalid_hardware");
    classes.set(v.part, c);
    const node = "p" + v.part;
    union(node, `v${c}:${v.kind}:${v.hash}`);
    if (c === "board") union(node, "board");
  }
  const numbers = new Map<string, number>();
  const seen = new Set<string>();
  const out: HwValue[] = [];
  for (const v of values) {
    const root = find("p" + v.part);
    if (!numbers.has(root)) numbers.set(root, numbers.size);
    const n = numbers.get(root)!;
    const k = `${n}:${v.kind}:${v.hash}`;
    if (!seen.has(k)) out.push({ part: n, kind: v.kind, hash: v.hash });
    seen.add(k);
  }
  return out;
}

/** The server's form of a report: HMACs under SETTINGS_KEY, and which key made them. */
export async function sealReport(env: Env, r: { virtual: boolean; values: HwValue[] }): Promise<Report & { key_id: string }> {
  const key_id = await keyId(env, "hwid");
  const values = await Promise.all(r.values.map(async (v) => ({ ...v, hash: (await mac(env, "hwid", v.hash)).hex })));
  return { state: r.virtual ? "virtual" : values.length ? "known" : "none", values, key_id };
}

// ---- comparing ----

interface Grouped {
  cls: Class;
  values: HwValue[];
}

function group(values: HwValue[]): Grouped[] {
  const m = new Map<number, Grouped>();
  for (const v of values) {
    let g = m.get(v.part);
    if (!g) m.set(v.part, (g = { cls: classOf(v.kind), values: [] }));
    g.values.push(v);
  }
  return [...m.values()];
}

/**
 * The same piece: a value in common that is not ignored, and no kind of value that both have but disagree on. The second
 * half keeps two disks apart that a vendor gave the same serial number (their identifiers differ), and two mainboards
 * with the same filler serial (their system UUIDs differ).
 */
function samePart(a: Grouped, b: Grouped, ignore: ReadonlySet<string>): boolean {
  if (a.cls !== b.cls) return false;
  let common = false;
  for (const kind of new Set(a.values.map((v) => v.kind))) {
    const theirs = b.values.filter((v) => v.kind === kind);
    if (!theirs.length) continue;
    const equal = a.values.filter((v) => v.kind === kind && theirs.some((w) => w.hash === v.hash));
    if (!equal.length) return false;
    if (equal.some((v) => !ignore.has(v.hash))) common = true;
  }
  return common;
}

export interface Match {
  /** parts both have */
  shared: number;
  /** parts of the first that can tell anything */
  of: number;
  /** two shared parts, not all of them disks */
  match: boolean;
}

export function compare(a: HwValue[], b: HwValue[], ignore: ReadonlySet<string> = new Set()): Match {
  const mine = group(a).filter((g) => g.values.some((v) => !ignore.has(v.hash)));
  const theirs = group(b);
  const used = new Set<number>();
  let shared = 0;
  let notDisk = 0;
  for (const g of mine) {
    const i = theirs.findIndex((h, n) => !used.has(n) && samePart(g, h, ignore));
    if (i < 0) continue;
    used.add(i);
    shared++;
    if (g.cls !== "disk") notDisk++;
  }
  return { shared, of: mine.length, match: shared >= 2 && notDisk >= 1 };
}

/** How many parts of each class. */
export function countParts(values: HwValue[]): Record<Class, number> {
  const n = { nic: 0, disk: 0, board: 0 };
  for (const g of group(values)) n[g.cls]++;
  return n;
}

/** Whether a block on these parts could ever refuse anything: two parts that tell something, not only disks. */
export function blockable(values: HwValue[], ignore: ReadonlySet<string>): "ok" | "no_hardware_id" | "too_few_parts" {
  if (!values.length) return "no_hardware_id";
  return compare(values, values, ignore).match ? "ok" : "too_few_parts";
}

// ---- reading ----

type Row = HwValue & { owner: string };

function byOwner(rows: Row[]): Map<string, HwValue[]> {
  const m = new Map<string, HwValue[]>();
  for (const { owner, ...v } of rows) {
    const l = m.get(owner);
    if (l) l.push(v);
    else m.set(owner, [v]);
  }
  return m;
}

/** The parts of these computers that were hashed under the current key. */
export async function partsOfDevices(env: Env, ids: string[], key: string): Promise<Map<string, HwValue[]>> {
  if (!key || !ids.length) return new Map();
  const { results } = await env.DB.prepare(
    `SELECT device_id AS owner, part, kind, hash FROM device_hardware
      WHERE device_id IN (SELECT value FROM json_each(?1)) AND key_id = ?2 ORDER BY device_id, part, kind, hash`,
  )
    .bind(JSON.stringify(ids), key)
    .all<Row>();
  return byOwner(results);
}

/** Which of these hashes connected or former computers of more than COMMON_ACCOUNTS accounts have. */
export async function commonHashes(env: Env, hashes: string[]): Promise<Set<string>> {
  if (!hashes.length) return new Set();
  const { results } = await env.DB.prepare(
    `SELECT h.hash AS hash FROM device_hardware h JOIN devices d ON d.id = h.device_id
      WHERE h.hash IN (SELECT value FROM json_each(?1)) GROUP BY h.hash HAVING COUNT(DISTINCT d.account_id) > ${COMMON_ACCOUNTS}`,
  )
    .bind(JSON.stringify(hashes))
    .all<{ hash: string }>();
  return new Set(results.map((r) => r.hash));
}

export interface BlockParts {
  /** the computer that was blocked */
  device_id: string;
  values: HwValue[];
}

/** The blocks that share a value with `hashes`, with all their parts. */
export async function blocksSharing(env: Env, hashes: string[], key: string): Promise<BlockParts[]> {
  if (!key || !hashes.length) return [];
  const { results } = await env.DB.prepare(
    `SELECT b.device_id AS owner, p.part AS part, p.kind AS kind, p.hash AS hash
       FROM hardware_blocks b JOIN hardware_block_parts p ON p.block_id = b.id
      WHERE b.key_id = ?2 AND b.id IN (SELECT block_id FROM hardware_block_parts WHERE hash IN (SELECT value FROM json_each(?1)))
      ORDER BY b.id, p.part, p.kind, p.hash`,
  )
    .bind(JSON.stringify(hashes), key)
    .all<Row>();
  return [...byOwner(results)].map(([device_id, values]) => ({ device_id, values }));
}

/** The stored report of a pending enrollment, or null. */
export function storedReport(json: string | null): (Report & { key_id: string }) | null {
  if (!json) return null;
  try {
    return JSON.parse(json) as Report & { key_id: string };
  } catch {
    return null;
  }
}

/** Whether a block refuses a computer with these parts. */
export async function isBlocked(env: Env, r: (Report & { key_id: string }) | null): Promise<boolean> {
  if (!r?.values.length) return false;
  const hashes = r.values.map((v) => v.hash);
  const blocks = await blocksSharing(env, hashes, r.key_id);
  if (!blocks.length) return false;
  const ignore = await commonHashes(env, hashes);
  return blocks.some((b) => compare(b.values, r.values, ignore).match);
}

// ---- the computers' routes ----

/** Statements that make these the parts of a computer, only while it exists and is not revoked. */
export function storeStmts(env: Env, deviceId: string, r: Report & { key_id: string }, now: number): D1PreparedStatement[] {
  const live = "EXISTS (SELECT 1 FROM devices WHERE id = ?1 AND revoked_at IS NULL)";
  return [
    env.DB.prepare(`DELETE FROM device_hardware WHERE device_id = ?1 AND ${live}`).bind(deviceId),
    env.DB.prepare(
      `INSERT OR IGNORE INTO device_hardware (device_id, part, kind, hash, key_id, seen_at)
       SELECT ?1, json_extract(value, '$.part'), json_extract(value, '$.kind'), json_extract(value, '$.hash'), ?3, ?4 FROM json_each(?2) WHERE ${live}`,
    ).bind(deviceId, JSON.stringify(r.values), r.key_id, now),
    env.DB.prepare(`UPDATE devices SET hardware_state = ?2 WHERE id = ?1 AND revoked_at IS NULL`).bind(deviceId, r.state),
  ];
}

/**
 * POST /api/enroll/hardware (public): the parts of the computer that waits for approval. Only its own code, only while
 * pending, only once, and it writes nothing but that enrollment's row. The answer says nothing about blocks.
 */
export async function enrollHardware(req: Request, env: Env): Promise<Response> {
  const body = await readJson(req);
  const dc = body.device_code;
  if (typeof dc !== "string" || !DEVICE_CODE_RE.test(dc)) bad("invalid_device_code");
  const report = parseReport(body);
  const hash = await sha256hex(dc as string);
  const now = Date.now();
  const row = await env.DB.prepare("SELECT 1 AS x FROM enrollments WHERE device_code_hash = ?1 AND status = 'pending' AND expires_at > ?2")
    .bind(hash, now)
    .first();
  if (!row) throw new HttpError(404, "unknown_device_code");
  const sealed = await sealReport(env, report);
  await env.DB.prepare("UPDATE enrollments SET hardware = ?1 WHERE device_code_hash = ?2 AND status = 'pending' AND hardware IS NULL")
    .bind(JSON.stringify(sealed), hash)
    .run();
  return json({ ok: true });
}

/** POST /api/device/hardware: a connected computer's parts (after an update, and when they change). */
export async function deviceHardware(req: Request, env: Env, dev: DeviceCtx): Promise<Response> {
  const sealed = await sealReport(env, parseReport(await readJson(req)));
  const now = Date.now();
  await env.DB.batch(storeStmts(env, dev.id, sealed, now));
  return json({ ok: true });
}

/** Whether the server has nothing usable of this computer's hardware, so that it should send it. */
export async function hardwareMissing(env: Env, deviceId: string): Promise<boolean> {
  const { blocking, keyId: key } = await currentKey(env);
  if (blocking !== "ok") return false;
  const r = await env.DB.prepare(
    `SELECT hardware_state AS state, EXISTS (SELECT 1 FROM device_hardware WHERE device_id = ?1 AND key_id = ?2) AS n FROM devices WHERE id = ?1`,
  )
    .bind(deviceId, key)
    .first<{ state: string | null; n: number }>();
  return !!r && (r.state === null || (r.state === "known" && !r.n));
}

/** Kept for a revoked computer (DESIGN section 99): 90 days. A block keeps its own copy until it is lifted. */
export const KEEP_REVOKED_MS = 90 * 24 * 3600 * 1000;

export async function purgeOldHardware(env: Env, now = Date.now()): Promise<void> {
  await env.DB.prepare("DELETE FROM device_hardware WHERE device_id IN (SELECT id FROM devices WHERE revoked_at IS NOT NULL AND revoked_at < ?1)")
    .bind(now - KEEP_REVOKED_MS)
    .run();
}
