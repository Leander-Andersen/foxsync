import { resetSigned, resolveLatest, signed } from "./agent";
import { asAdmin } from "./admins";
import { bootstrapAdmins, type DeviceCtx, type Actor } from "./auth";
import { HttpError, auditStmt, bad, json, readJson } from "./util";

/**
 * Update control (DESIGN section 49): the administrator decides which agent version the computers run.
 * Versions come from R2: agent/<v>/manifest.json (+ .sig) per version, and the legacy agent/manifest.json.
 */
export const VERSION_RE = /^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]{1,32})?$/;
const LEGACY = "agent/manifest.json";
const LIST_TTL_MS = 30_000;
/** Pruning keeps the target, the legacy manifest's version and this many of the newest versions. */
export const KEEP_NEWEST = 4;

/** Same ordering as agent/internal/release Compare: a pre-release is older than its release; numeric parts numerically. */
export function compareVersions(a: string, b: string): number {
  const pa = parse(a);
  const pb = parse(b);
  for (let i = 0; i < 3; i++) if (pa.n[i] !== pb.n[i]) return pa.n[i]! < pb.n[i]! ? -1 : 1;
  if (pa.pre === "" && pb.pre === "") return 0;
  if (pa.pre === "") return 1;
  if (pb.pre === "") return -1;
  const ia = pa.pre.split(".");
  const ib = pb.pre.split(".");
  for (let i = 0; i < ia.length && i < ib.length; i++) {
    const na = /^[0-9]+$/.test(ia[i]!) ? Number(ia[i]) : null;
    const nb = /^[0-9]+$/.test(ib[i]!) ? Number(ib[i]) : null;
    let c: number;
    if (na !== null && nb !== null) c = na === nb ? 0 : na < nb ? -1 : 1;
    else if (na !== null) c = -1;
    else if (nb !== null) c = 1;
    else c = ia[i]! === ib[i]! ? 0 : ia[i]! < ib[i]! ? -1 : 1;
    if (c !== 0) return c;
  }
  return ia.length === ib.length ? 0 : ia.length < ib.length ? -1 : 1;
}

function parse(v: string): { n: number[]; pre: string } {
  if (!VERSION_RE.test(v)) throw new Error("bad version");
  const i = v.indexOf("-");
  return { n: (i < 0 ? v : v.slice(0, i)).split(".").map(Number), pre: i < 0 ? "" : v.slice(i + 1) };
}

export const isPlain = (v: string): boolean => !v.includes("-");

/** The version an agent reports in "foxsync-agent/<version> (...)"; null for the old "foxsync-agent/0" and anything else. */
export function versionFromUserAgent(ua: string | null): string | null {
  const m = /^foxsync-agent\/([0-9A-Za-z.+-]{1,48})(?: |$)/.exec(ua ?? "");
  return m && VERSION_RE.test(m[1]!) ? m[1]! : null;
}

/**
 * A release may hold no Windows programs ("a Linux release": its signed manifest lists none). Windows is then served,
 * offered, held to and told about the newest version that has them; Linux the newest as always (DESIGN section 107).
 */
export type System = "linux" | "windows";

/** A computer's foxsync and install.ps1 say which system they are; everything else is Linux. */
export function systemOf(ua: string | null | undefined): System {
  return /^foxsync-(agent\/\S+ \(windows;|install \(windows\))/.test(ua ?? "") ? "windows" : "linux";
}

const WINDOWS_FILES = ["foxsync-windows-amd64.exe", "foxsyncw-windows-amd64.exe"];

export interface Available {
  /** the signed manifest lists the Windows programs */
  windows: boolean;
  version: string;
  /** a per-version manifest exists (false: only the legacy manifest.json carries this version) */
  per_version: boolean;
}
interface AvailableSet {
  versions: Available[];
  legacy: string | null;
  legacy_windows: boolean;
}

let listCache: { at: number; v: AvailableSet } | null = null;
/** How long an isolate keeps the R2 list and the effective target. A change by an administrator reaches other isolates within this. */
const EFFECTIVE_TTL_MS = 30_000;
/** Tests only. */
export function resetTargetCache(): void {
  listCache = null;
  baseCache = null;
  resetSigned();
}

/** What a manifest in R2 whose signature verifies against the release key says; null otherwise (missing, unsigned, tampered). */
export async function verifiedRelease(env: Env, base: string, fresh = false): Promise<{ version: string; windows: boolean } | null> {
  try {
    const o = await signed(env, base, fresh);
    if (!o) return null;
    const m = JSON.parse(new TextDecoder().decode(o.data)) as { version?: unknown; files?: Record<string, unknown> };
    const v = m.version;
    return typeof v === "string" && VERSION_RE.test(v) ? { version: v, windows: WINDOWS_FILES.some((f) => !!m.files?.[f]) } : null;
  } catch {
    return null;
  }
}

/** Every version an administrator may pick, newest first. Cached a few seconds per isolate (`fresh` bypasses). */
export async function availableVersions(env: Env, fresh = false, now = Date.now()): Promise<AvailableSet> {
  if (!fresh && listCache && now - listCache.at < LIST_TTL_MS) return listCache.v;
  const have = new Map<string, { m: boolean; s: boolean }>();
  let cursor: string | undefined;
  do {
    const page = await env.BLOBS.list({ prefix: "agent/", cursor });
    for (const o of page.objects) {
      const m = /^agent\/([^/]+)\/manifest\.json(\.sig)?$/.exec(o.key);
      if (!m || !VERSION_RE.test(m[1]!)) continue;
      const e = have.get(m[1]!) ?? { m: false, s: false };
      if (m[2]) e.s = true;
      else e.m = true;
      have.set(m[1]!, e);
    }
    cursor = page.truncated ? page.cursor : undefined;
  } while (cursor);
  // all at once, and read again from R2: this list is kept LIST_TTL_MS, and what it rests on must not be older than that
  const read = (base: string) => verifiedRelease(env, base, true);
  const [old, ...own] = await Promise.all([read(LEGACY), ...[...have].map(async ([v, e]) => ({ v, r: e.m && e.s ? await read(`agent/${v}/manifest.json`) : null }))]);
  const legacy = old?.version ?? null;
  const out = new Map<string, Available>();
  // only a manifest that verifies counts: an unsigned or tampered upload must never become the default for the fleet
  for (const { v, r } of own) if (r && r.version === v) out.set(v, { version: v, per_version: true, windows: r.windows });
  if (legacy && !out.has(legacy)) out.set(legacy, { version: legacy, per_version: false, windows: old!.windows });
  const versions = [...out.values()].sort((a, b) => compareVersions(b.version, a.version));
  // a plain release's legacy manifest is the Linux-only copy of its own: what the version has is what counts
  const v = { versions, legacy, legacy_windows: !!legacy && !!out.get(legacy)?.windows };
  listCache = { at: now, v };
  return v;
}

export interface StoredTarget {
  version: string;
  rollback: boolean;
  updated_at: number;
  updated_by: string | null;
}

const STORED_SQL = "SELECT version, rollback, updated_at, updated_by FROM update_target WHERE id = 1";
type StoredRow = { version: string; rollback: number; updated_at: number; updated_by: string | null };
const storedOf = (r: StoredRow | null | undefined): StoredTarget | null =>
  r ? { version: r.version, rollback: r.rollback === 1, updated_at: r.updated_at, updated_by: r.updated_by } : null;

export async function loadStored(env: Env): Promise<StoredTarget | null> {
  return storedOf(await env.DB.prepare(STORED_SQL).first<StoredRow>());
}

/** What the administrators chose (lock, server channel, minimum on main), in one round trip. */
async function loadChoices(env: Env): Promise<{ stored: StoredTarget | null; server: Channel; minRow: string | null }> {
  const [lock, settings] = await env.DB.batch([env.DB.prepare(STORED_SQL), env.DB.prepare("SELECT key, value FROM server_settings WHERE key IN ('update_channel', 'min_main_version')")]);
  const set = new Map((settings!.results as { key: string; value: string }[]).map((r) => [r.key, r.value]));
  const min = set.get("min_main_version");
  return { stored: storedOf(lock!.results[0] as StoredRow | undefined), server: channelOfSetting(set.get("update_channel")), minRow: min && VERSION_RE.test(min) ? min : null };
}

/** The two release channels (DESIGN section 49.7). main = newest plain release; beta = newest published version of any kind. */
export type Channel = "main" | "beta";
export const CHANNELS: readonly Channel[] = ["main", "beta"];

/** The channel a request names in `x-foxsync-channel`; null = none (absent, empty or any other value): the request follows the server. */
export function channelFromHeader(v: string | null | undefined): Channel | null {
  const s = v?.trim().toLowerCase();
  return s === "beta" || s === "main" ? s : null;
}

/**
 * The test builds 0.11.0-b.1 to -b.3 computed the channel header from their own settings. Their header is advisory only:
 * ignored everywhere, so they follow the server's channel on the manifest and in the device answers alike (no mismatch).
 */
export function ignoresChannelHeader(ua: string | null): boolean {
  const v = versionFromUserAgent(ua);
  return v !== null && compareVersions(v, "0.11.0-b.1") >= 0 && compareVersions(v, "0.11.0-b.3") <= 0;
}

/** The channel an UNAUTHENTICATED request (manifest, installers) is served: its header, else the server's channel (null). */
export function manifestChannel(header: string | null | undefined, ua: string | null): Channel | null {
  return ignoresChannelHeader(ua) ? null : channelFromHeader(header);
}

/** The channel an authenticated device is served: its account's override, else the server's channel (null). */
export function deviceChannel(override: Channel | null | undefined, ua: string | null): Channel | null {
  return ignoresChannelHeader(ua) ? null : (override ?? null);
}

export interface Effective {
  /** null: nothing is published */
  version: string | null;
  rollback: boolean;
  /** "set": the administrator's lock; "default": the channel's version */
  source: "set" | "default";
  /** the stored lock is no longer in R2, so the channel's version applies */
  stale: boolean;
  /** the newest plain release (the main channel) */
  default_version: string | null;
  /** the channel this answer was computed for (the request's, else the server's) */
  channel: Channel;
  /** the server-wide channel */
  server_channel: Channel;
  main_version: string | null;
  beta_version: string | null;
  /** the oldest agent version that may upload on this answer's channel (see commitFloor); null: no floor */
  commit_floor: string | null;
  /** Windows only: the administrator's lock has no Windows programs, so Windows computers stay on the channel's version */
  lock_without_windows?: boolean;
}

/** The newest plain release; when R2 has none, the legacy manifest's version (what agents followed before 0.11). */
export function defaultVersion(av: AvailableSet): string | null {
  return av.versions.find((a) => isPlain(a.version))?.version ?? av.legacy ?? av.versions[0]?.version ?? null;
}

/** The newest published version of any kind, never below the main channel's version. */
export function betaVersion(av: AvailableSet): string | null {
  const main = defaultVersion(av);
  const newest = av.versions[0]?.version ?? null;
  if (!main) return newest;
  if (!newest) return main;
  return compareVersions(newest, main) > 0 ? newest : main;
}

interface Base {
  server: Channel;
  main: string | null;
  beta: string | null;
  /** the lock, when it names a published version */
  lock: StoredTarget | null;
  stale: boolean;
  /** every published plain release, newest first (the legacy manifest's version counts) */
  plain: string[];
  /** the administrator's chosen minimum on the main channel (server_settings 'min_main_version'), when still published */
  minMain: string | null;
  /** the stored lock, whether or not this system can have it: it only ever lowers the floor */
  lowest: string | null;
  lockWithoutWindows: boolean;
}
let baseCache: { at: number; v: Record<System, Base> } | null = null;

/** What one system can get of what is published. */
function view(av: AvailableSet, system: System): AvailableSet {
  if (system === "linux") return av;
  const versions = av.versions.filter((a) => a.windows);
  return { versions, legacy: av.legacy_windows ? av.legacy : null, legacy_windows: av.legacy_windows };
}

/**
 * The target for a channel: the administrator's lock when set (and still published), else the channel's version.
 * The R2 list and the lock are cached per isolate for EFFECTIVE_TTL_MS (every device request asks); setting or clearing
 * the lock drops this isolate's copy at once.
 */
export async function effectiveTarget(env: Env, requested: Channel | null = null, system: System = "linux", now = Date.now()): Promise<Effective> {
  if (!baseCache || now - baseCache.at >= EFFECTIVE_TTL_MS) {
    const [av, { stored, server, minRow }] = await Promise.all([availableVersions(env), loadChoices(env)]);
    const published = stored !== null && av.versions.some((a) => a.version === stored.version);
    const chosenMin = minRow && isPlain(minRow) && av.versions.some((a) => a.version === minRow) ? minRow : null;
    const base = (sys: System): Base => {
      const mine = view(av, sys);
      const lock = stored && mine.versions.some((a) => a.version === stored.version) ? stored : null;
      const plain = mine.versions.map((a) => a.version).filter(isPlain);
      if (mine.legacy && isPlain(mine.legacy) && !plain.includes(mine.legacy)) plain.push(mine.legacy);
      plain.sort((a, b) => compareVersions(b, a));
      return { server, main: defaultVersion(mine), beta: betaVersion(mine), lock, stale: stored !== null && !published, plain, minMain: chosenMin, lowest: published ? stored!.version : null, lockWithoutWindows: sys === "windows" && published && !lock };
    };
    baseCache = { at: now, v: { linux: base("linux"), windows: base("windows") } };
  }
  const b = baseCache.v[system];
  const channel = requested ?? b.server;
  const common = { server_channel: b.server, default_version: b.main, channel, main_version: b.main, beta_version: b.beta, commit_floor: commitFloor(b, channel), ...(b.lockWithoutWindows ? { lock_without_windows: true } : {}) };
  if (b.lock) return { version: b.lock.version, rollback: b.lock.rollback, source: "set", stale: false, ...common };
  return { version: channel === "beta" ? b.beta : b.main, rollback: false, source: "default", stale: b.stale, ...common };
}

/**
 * The commit floor (DESIGN section 58): the oldest agent version whose uploads the server accepts. Beta: the newest
 * published version. Main: one release behind the newest plain release (the only one when there is one), or the older
 * published release the administrator chose. A lock on a lower version lowers it. Nothing published: no floor.
 */
function commitFloor(b: Base, channel: Channel): string | null {
  let f: string | null;
  if (channel === "beta") f = b.beta;
  else {
    f = mainDefaultFloor(b.plain) ?? b.main;
    if (f && b.minMain && compareVersions(b.minMain, f) < 0) f = b.minMain;
  }
  if (f && b.lowest && compareVersions(b.lowest, f) < 0) f = b.lowest;
  return f;
}

/** One release behind the newest plain release; the newest when it is the only one. */
export function mainDefaultFloor(plain: string[]): string | null {
  return plain[1] ?? plain[0] ?? null;
}

/**
 * True when an agent may not upload under this floor. A known version is refused when it is below the floor (it is always
 * offered something newer: the floor never exceeds the served target). An unknown version (null: 0.10.x sends
 * "foxsync-agent/0") is judged by what it is actually served as its update (servedForUnknown, after the Linux-only and
 * legacy manifest fallback of agent.ts): refused when that is a 0.11 build or newer, because it can update to something that
 * keeps decisions; allowed when it is served nothing newer than 0.10.x (with only 0.10.9 published it already runs that,
 * and refusing it would freeze it). Without a served version the floor decides.
 */
export function agentTooOld(version: string | null, floor: string | null, servedForUnknown?: string | null): boolean {
  if (!floor) return false;
  if (version !== null && version.endsWith("-dev")) return false;
  if (version === null) return compareVersions(servedForUnknown ?? floor, "0.11.0-b.0") >= 0;
  return compareVersions(version, floor) < 0;
}

/**
 * Commit routes only. A computer whose agent is older than the floor of its channel gets 426 agent_too_old: the server
 * cannot read content, so it cannot tell a harmful merge by an old agent from a good one. Everything else (reads, blobs,
 * the update manifest) keeps working so the agent can fetch its update. A version with the prerelease tag "dev" is a
 * developer build (never published) and is exempt, which keeps the e2e suite independent of the releases it publishes.
 */
export async function requireCommitFloor(env: Env, dev: DeviceCtx, ua: string | null): Promise<void> {
  const eff = await effectiveTarget(env, deviceChannel(dev.updateChannel, ua), systemOf(ua));
  const floor = eff.commit_floor;
  if (!floor) return;
  const version = versionFromUserAgent(ua);
  // the version an unknown agent is served as its update, the way serveAgent answers it (shared code): it sends no channel
  // header, so it is served the server's channel whatever its account's override says
  const served = version === null ? ((await resolveLatest(env, ua, null)).target?.version ?? null) : null;
  if (!agentTooOld(version, floor, served)) return;
  throw new HttpError(426, "agent_too_old", { min_version: floor });
}

/** PUT: body { version: string | null }. A published plain release that the main channel may fall back to; null = one behind the newest. */
export async function putMinMain(req: Request, env: Env, actor: Actor): Promise<Response> {
  const body = await readJson(req);
  const version = body.version;
  if (version !== null && (typeof version !== "string" || !VERSION_RE.test(version) || !isPlain(version))) bad("invalid_version");
  if (version === null) {
    await asAdmin(env, actor, [env.DB.prepare("DELETE FROM server_settings WHERE key = 'min_main_version'"), auditStmt(env, actor.label, "min_main_version.clear", null)]);
  } else {
    const av = await availableVersions(env, true);
    if (!av.versions.some((a) => a.version === version)) bad("version_not_published", 404);
    await asAdmin(env, actor, [
      env.DB.prepare(
        `INSERT INTO server_settings (key, value, updated_at, updated_by) VALUES ('min_main_version', ?1, ?2, ?3)
         ON CONFLICT(key) DO UPDATE SET value = ?1, updated_at = ?2, updated_by = ?3`,
      ).bind(version, Date.now(), actor.label),
      auditStmt(env, actor.label, "min_main_version.set", version),
    ]);
  }
  baseCache = null;
  return json({ ok: true, version });
}

/** The server-wide channel (DESIGN section 49.7): the row in server_settings, main when there is none. */
export async function loadServerChannel(env: Env): Promise<Channel> {
  const r = await env.DB.prepare("SELECT value FROM server_settings WHERE key = 'update_channel'").first<{ value: string }>();
  return channelOfSetting(r?.value);
}
const channelOfSetting = (v: string | undefined): Channel => (v === "beta" ? "beta" : "main");

async function commitFloors(env: Env): Promise<{ main: string | null; beta: string | null; main_default: string | null; main_chosen: string | null; main_options: string[] }> {
  const [m, be] = await Promise.all([effectiveTarget(env, "main"), effectiveTarget(env, "beta")]);
  const b = baseCache!.v.linux;
  return { main: m.commit_floor, beta: be.commit_floor, main_default: mainDefaultFloor(b.plain), main_chosen: b.minMain, main_options: b.plain };
}

/** PUT: body { channel: "main" | "beta" }. Every computer without an account override follows it. */
export async function putServerChannel(req: Request, env: Env, actor: Actor): Promise<Response> {
  const body = await readJson(req);
  const channel = body.channel;
  if (channel !== "main" && channel !== "beta") bad("invalid_channel");
  const from = await loadServerChannel(env);
  await asAdmin(env, actor, [
    env.DB.prepare(
      `INSERT INTO server_settings (key, value, updated_at, updated_by) VALUES ('update_channel', ?1, ?2, ?3)
       ON CONFLICT(key) DO UPDATE SET value = ?1, updated_at = ?2, updated_by = ?3`,
    ).bind(channel, Date.now(), actor.label),
    auditStmt(env, actor.label, "update_channel.set", null, { from, to: channel }),
  ]);
  baseCache = null;
  return json({ ok: true, channel });
}

/** Adds the target to a response (device routes and the manifest endpoints). Never breaks the request it decorates. */
export async function withTargetHeaders(env: Env, res: Response, t?: Effective, channel: Channel | null = null, announce = false, system: System = "linux"): Promise<Response> {
  try {
    const eff = t ?? (await effectiveTarget(env, channel, system));
    if (!eff.version) return res;
    const out = new Response(res.body, res);
    out.headers.set("x-foxsync-target", eff.version);
    // device answers say which channel this computer's account follows; the agent echoes it on its manifest fetch
    if (announce) {
      out.headers.set("x-foxsync-channel", eff.channel);
      // who decided: the administrator set a channel for this account, or the computer follows the server
      out.headers.set("x-foxsync-channel-source", channel !== null ? "account" : "server");
    }
    if (eff.rollback) out.headers.set("x-foxsync-rollback", "1");
    // the target is the administrator's lock, not the channel's version (the agent says so in its status lines)
    if (eff.source === "set") out.headers.set("x-foxsync-locked", "1");
    return out;
  } catch {
    return res;
  }
}

/** Device route: remember which version the device runs (at most one write a minute unless it changed). */
export async function recordAgentVersion(env: Env, deviceId: string, ua: string | null, now: number): Promise<void> {
  const v = versionFromUserAgent(ua);
  if (!v) return;
  await env.DB.prepare(
    "UPDATE devices SET agent_version = ?1, agent_version_at = ?2, agent_os = ?5 WHERE id = ?3 AND (agent_version IS NOT ?1 OR agent_os IS NOT ?5 OR agent_version_at IS NULL OR agent_version_at < ?4)",
  )
    .bind(v, now, deviceId, now - 60_000, systemOf(ua))
    .run();
}

interface ManifestInfo {
  min_version: string | null;
  published_at: string | null;
}
async function manifestInfo(env: Env, a: Available): Promise<ManifestInfo> {
  try {
    const o = await signed(env, a.per_version ? `agent/${a.version}/manifest.json` : LEGACY);
    if (!o) return { min_version: null, published_at: null };
    const m = JSON.parse(new TextDecoder().decode(o.data)) as { min_version?: unknown; published_at?: unknown };
    return {
      min_version: typeof m.min_version === "string" && VERSION_RE.test(m.min_version) ? m.min_version : null,
      published_at: typeof m.published_at === "string" ? m.published_at.slice(0, 40) : null,
    };
  } catch {
    return { min_version: null, published_at: null };
  }
}

/** GET (admin web app and, for the CLI, an admin's device): the state of update control. */
export async function getTargetOverview(env: Env): Promise<Response> {
  const [av, stored] = await Promise.all([availableVersions(env, true), loadStored(env)]);
  baseCache = null;
  const eff = await effectiveTarget(env);
  const [win, winMain, winBeta] = await Promise.all([effectiveTarget(env, null, "windows"), effectiveTarget(env, "main", "windows"), effectiveTarget(env, "beta", "windows")]);
  const available = await Promise.all(
    av.versions.map(async (a) => ({ version: a.version, plain: isPlain(a.version), windows: a.windows, ...(await manifestInfo(env, a)) })),
  );
  const [byVersion, reached] = await env.DB.batch([
    env.DB.prepare("SELECT agent_version AS version, agent_os AS os, COUNT(*) AS n FROM devices WHERE revoked_at IS NULL GROUP BY agent_version, agent_os"),
    // those a change of the server's channel reaches: their account has no channel of its own
    env.DB.prepare(
      "SELECT COUNT(*) AS n FROM devices d LEFT JOIN accounts a ON a.id = d.account_id WHERE d.revoked_at IS NULL AND (a.update_channel IS NULL OR a.update_channel NOT IN ('main', 'beta'))",
    ),
  ]);
  const results = byVersion!.results as { version: string | null; os: string | null; n: number }[];
  const following = reached!.results[0] as { n: number };
  return json({
    devices_following: following.n,
    target: { version: eff.version, rollback: eff.rollback, source: eff.source, stale: eff.stale },
    stored: stored ? { version: stored.version, rollback: stored.rollback, updated_at: stored.updated_at, updated_by: stored.updated_by } : null,
    default_version: eff.default_version,
    // the two channels and the lock (DESIGN section 49.7): the lock is `stored` (null = none), `target.source` says whether it is in force
    channels: { main: eff.main_version, beta: eff.beta_version },
    // the minimum agent version for uploads (DESIGN section 58): per channel, and the administrator's choice for main
    commit_floor: await commitFloors(env),
    server_channel: eff.server_channel,
    available,
    devices_by_version: results.map((r) => ({ version: r.version, os: r.os, count: r.n })),
    // what Windows computers get where that is something else (a release without Windows programs)
    windows: {
      version: win.version,
      channels: { main: winMain.version === null ? null : winMain.main_version, beta: winBeta.beta_version },
      commit_floor: { main: winMain.commit_floor, beta: winBeta.commit_floor },
      lock_without_windows: !!win.lock_without_windows,
    },
  });
}

/** PUT: body { version, rollback? }. The version must be in R2 right now. */
export async function putTarget(req: Request, env: Env, actor: Actor): Promise<Response> {
  const body = await readJson(req);
  const version = body.version;
  if (typeof version !== "string" || !VERSION_RE.test(version)) bad("invalid_version");
  const rollback = body.rollback === undefined ? false : body.rollback;
  if (typeof rollback !== "boolean") bad("invalid_rollback");
  const av = await availableVersions(env, true);
  if (!av.versions.some((a) => a.version === version)) bad("version_not_published", 404);
  const now = Date.now();
  await asAdmin(env, actor, [
    env.DB.prepare(
      `INSERT INTO update_target (id, version, rollback, updated_at, updated_by) VALUES (1, ?1, ?2, ?3, ?4)
       ON CONFLICT(id) DO UPDATE SET version = ?1, rollback = ?2, updated_at = ?3, updated_by = ?4`,
    ).bind(version, rollback ? 1 : 0, now, actor.label),
    auditStmt(env, actor.label, rollback ? "update_target.rollback" : "update_target.set", version),
  ]);
  baseCache = null;
  return json({ ok: true, version, rollback });
}

/** DELETE: remove the lock; every computer follows its channel again. */
export async function clearTarget(env: Env, actor: Actor): Promise<Response> {
  await asAdmin(env, actor, [env.DB.prepare("DELETE FROM update_target WHERE id = 1"), auditStmt(env, actor.label, "update_target.clear", null)]);
  baseCache = null;
  return json({ ok: true });
}

/**
 * The CLI reaches the same routes with a device token. Only devices of an account that has an administrator identity
 * may (the web app's admin check, applied to the device's account). Returns that administrator's email for the audit log.
 */
export async function requireAdminDevice(env: Env, dev: DeviceCtx): Promise<string> {
  const { results } = await env.DB.prepare("SELECT email FROM identities WHERE account_id = ?1 LIMIT 50").bind(dev.accountId).all<{ email: string }>();
  const boot = bootstrapAdmins(env);
  for (const r of results) {
    if (boot.has(r.email)) return r.email;
    if ((await env.DB.prepare("SELECT 1 AS x FROM admins WHERE email = ?1").bind(r.email).first()) !== null) return r.email;
  }
  throw new HttpError(403, "forbidden");
}
