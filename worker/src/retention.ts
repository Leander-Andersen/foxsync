/*
 * Backup retention (DESIGN section 34). Pure code: no D1, no clock, so the rules can be tested against the
 * Proxmox Backup Server examples. The database side lives in prune.ts, retentionConfig.ts and retentionAdmin.ts.
 */

export const RULE_KEYS = ["keep_last", "keep_hourly", "keep_daily", "keep_weekly", "keep_monthly", "keep_yearly"] as const;
export type RuleKey = (typeof RULE_KEYS)[number];
/** Each rule is a non-negative integer; 0 means off. */
export type Rules = Record<RuleKey, number>;

/** Environment defaults used until an administrator stores others. */
export const BUILTIN_RULES: Readonly<Rules> = Object.freeze({
  keep_last: 10,
  keep_hourly: 24,
  keep_daily: 14,
  keep_weekly: 8,
  keep_monthly: 12,
  keep_yearly: 2,
});
export const BUILTIN_LIMIT_BYTES = 20 * 1024 * 1024 * 1024; // 20 GiB
export const MIN_LIMIT_BYTES = 100 * 1024 * 1024; // 100 MiB
export const MAX_LIMIT_BYTES = 10 * 1024 ** 4; // 10 TiB
export const MAX_RULE = 1000;

export const anyRuleOn = (r: Rules): boolean => RULE_KEYS.some((k) => r[k] > 0);

export interface SnapInfo {
  id: string;
  created_at: number;
  /** a layer head: never pruned */
  head?: boolean;
  /** the base a non-revoked computer reported: never pruned, like a head */
  pinned?: boolean;
}

const pad = (n: number, w = 2) => String(n).padStart(w, "0");
const DAY = 86_400_000;

/** ISO 8601 week of a UTC instant as "YYYY-Www" (the week belongs to the year that holds its Thursday). */
export function isoWeekId(ms: number): string {
  const dayNum = (new Date(ms).getUTCDay() + 6) % 7; // Monday = 0
  const midnight = Math.floor(ms / DAY) * DAY;
  const thursday = midnight - dayNum * DAY + 3 * DAY;
  const year = new Date(thursday).getUTCFullYear();
  const week = Math.floor((thursday - Date.UTC(year, 0, 1)) / (7 * DAY)) + 1;
  return `${year}-W${pad(week)}`;
}

/** The UTC period an instant falls into, per rule (PBS strftime ids: %Y/%m/%d/%H, ISO week, %Y/%m, %Y). */
function periodId(rule: Exclude<RuleKey, "keep_last">, ms: number): string {
  const d = new Date(ms);
  const y = d.getUTCFullYear();
  switch (rule) {
    case "keep_hourly":
      return `${y}/${pad(d.getUTCMonth() + 1)}/${pad(d.getUTCDate())}/${pad(d.getUTCHours())}`;
    case "keep_daily":
      return `${y}/${pad(d.getUTCMonth() + 1)}/${pad(d.getUTCDate())}`;
    case "keep_weekly":
      return isoWeekId(ms);
    case "keep_monthly":
      return `${y}/${pad(d.getUTCMonth() + 1)}`;
    case "keep_yearly":
      return String(y);
  }
}

/** Newest first; the id breaks ties (ULIDs sort by time). */
export function newestFirst<T extends { id: string; created_at: number }>(a: T, b: T): number {
  return b.created_at - a.created_at || (a.id < b.id ? 1 : a.id > b.id ? -1 : 0);
}
const oldestFirst = <T extends { id: string; created_at: number }>(a: T, b: T): number => newestFirst(b, a);

/**
 * Which snapshots of ONE group (one profile + layer) survive. Proxmox Backup Server semantics (pbs-datastore
 * prune.rs, mark_selections):
 *  - keep-last keeps the N newest;
 *  - then hourly, daily, weekly, monthly, yearly, in that order: walk newest to oldest and keep the newest snapshot of
 *    each period until N periods are kept. A snapshot that an earlier rule kept covers its period for the later rules
 *    without using up their count. A snapshot an earlier rule discarded stays discarded.
 * On top of PBS: heads and the newest snapshot of the group are always kept, and when every rule is off nothing is
 * pruned. `_now` is accepted so callers pass one clock; the rules themselves are calendar based.
 */
export function selectKeep(snaps: SnapInfo[], rules: Rules, _now: number = 0): Set<string> {
  const keep = new Set<string>();
  if (snaps.length === 0) return keep;
  const list = [...snaps].sort(newestFirst);
  if (!anyRuleOn(rules)) return new Set(list.map((s) => s.id));

  const mark = new Map<string, boolean>(); // true = keep, false = remove
  const select = (n: number, idOf: (s: SnapInfo) => string) => {
    if (n <= 0) return;
    const covered = new Set<string>();
    for (const s of list) if (mark.get(s.id) === true) covered.add(idOf(s));
    const taken = new Set<string>();
    for (const s of list) {
      if (mark.has(s.id)) continue;
      const pid = idOf(s);
      if (covered.has(pid)) continue;
      if (!taken.has(pid)) {
        if (taken.size >= n) break;
        taken.add(pid);
        mark.set(s.id, true);
      } else {
        mark.set(s.id, false);
      }
    }
  };
  select(rules.keep_last, (s) => s.id);
  for (const k of ["keep_hourly", "keep_daily", "keep_weekly", "keep_monthly", "keep_yearly"] as const) {
    select(rules[k], (s) => periodId(k, s.created_at));
  }
  for (const s of list) if (mark.get(s.id) === true || s.head || s.pinned) keep.add(s.id);
  keep.add(list[0]!.id);
  return keep;
}

// ---------------------------------------------------------------------------------------------------------------
// Account model: what pruning would keep, and the bytes that stop being referenced. Mirrors the reference graph of
// DESIGN section 33 (snapshot_blobs birth/death events, ref_parent chains) without touching the database.
// ---------------------------------------------------------------------------------------------------------------

export interface ModelSnap {
  id: string;
  /** the group is profile_id + layer */
  profile_id: string;
  layer: string;
  created_at: number;
  ref_parent: string | null;
  ref_base: number;
  manifest_blob: string;
  manifest_size: number;
  head: boolean;
  /** a base a non-revoked computer reported (device_bases): kept and never limit-pruned, like a head */
  pinned?: boolean;
}
export interface ModelEvent {
  snapshot_id: string;
  blob_id: string;
  dead: number;
  /** size of the blob for a birth; 0 for a death */
  size: number;
}

export interface Plan {
  /** removed by the retention rules */
  retentionRemove: string[];
  /** removed afterwards because the account is over its storage limit (oldest first) */
  limitRemove: string[];
  freedByRetention: number;
  freedByLimit: number;
  usedBytes: number;
  /** used_bytes if the plan were applied */
  projectedBytes: number;
  /** bytes referenced by the layer heads (what a restore needs) */
  headBytes: number;
  snapshotsBefore: number;
  snapshotsAfter: number;
}

const BIG = 2 ** 30;

/**
 * Plan the pruning of one account. `limitBytes` null = no storage limit step. `rules` is one set for every profile, or
 * a function giving each profile its own (backup groups, DESIGN section 97).
 *
 * Bytes freed by removing a set R of snapshots = blobs (and manifests) that no surviving snapshot references. A
 * removal never changes the set of a survivor (foldAndDelete keeps them intact), so one walk over the reference
 * forest is enough: for every blob we record the highest "removal rank" of the survivors that reference it. Removing
 * the k oldest prunable survivors frees exactly the blobs whose rank is below k, which makes the limit step a prefix
 * sum instead of a re-simulation per snapshot. Shared chunks are counted once, because a blob is one entry.
 */
export function planAccount(snaps: ModelSnap[], events: ModelEvent[], rules: Rules | ((profileId: string) => Rules), limitBytes: number | null, usedBytes: number): Plan {
  // 1. retention rules, per group
  const groups = new Map<string, ModelSnap[]>();
  for (const s of snaps) {
    const k = s.profile_id + "\u0000" + s.layer;
    const g = groups.get(k);
    if (g) g.push(s);
    else groups.set(k, [s]);
  }
  const removed = new Set<string>();
  const newest = new Set<string>();
  for (const g of groups.values()) {
    const keep = selectKeep(g, typeof rules === "function" ? rules(g[0]!.profile_id) : rules);
    for (const s of g) if (!keep.has(s.id)) removed.add(s.id);
    newest.add([...g].sort(newestFirst)[0]!.id);
  }
  const retentionRemove = snaps.filter((s) => removed.has(s.id)).sort(oldestFirst).map((s) => s.id);

  // 2. candidates for the limit step: surviving, not a head, not the newest of their group; oldest first
  const prunable = snaps.filter((s) => !removed.has(s.id) && !s.head && !s.pinned && !newest.has(s.id)).sort(oldestFirst);
  const rank = new Map<string, number>();
  prunable.forEach((s, i) => rank.set(s.id, i));

  // 3. blob table: sizes from birth rows and manifests
  const blobIdx = new Map<string, number>();
  const sizes: number[] = [];
  const idxOf = (id: string, size: number): number => {
    let i = blobIdx.get(id);
    if (i === undefined) {
      i = sizes.length;
      blobIdx.set(id, i);
      sizes.push(size);
    } else if (sizes[i] === 0 && size > 0) sizes[i] = size;
    return i;
  };
  const byId = new Map(snaps.map((s) => [s.id, s]));
  const evOf = new Map<string, number[]>(); // snapshot -> flat [blobIdx * 2 + dead]
  for (const e of events) {
    if (!byId.has(e.snapshot_id)) continue;
    const i = idxOf(e.blob_id, e.size);
    let l = evOf.get(e.snapshot_id);
    if (!l) evOf.set(e.snapshot_id, (l = []));
    l.push(i * 2 + (e.dead ? 1 : 0));
  }
  const manifestIdx = new Map<string, number>();
  for (const s of snaps) manifestIdx.set(s.id, idxOf(s.manifest_blob, s.manifest_size));

  // every blob some snapshot (removed or not) names starts as "referenced by a removed snapshot only" (-1);
  // -2 marks blobs only seen in death rows (never counted)
  const maxRank = new Int32Array(sizes.length).fill(-2);
  for (const l of evOf.values()) for (const v of l) if ((v & 1) === 0) maxRank[v >> 1] = -1;
  for (const m of manifestIdx.values()) maxRank[m] = -1;
  const inHead = new Uint8Array(sizes.length);

  // 4. walk the forest
  walkForest(snaps, byId, evOf, (s, present) => {
    const id = s.id;
    const r = removed.has(id) ? -1 : (rank.get(id) ?? BIG);
    if (r < 0 && !s.head) return;
    const m = manifestIdx.get(id)!;
    if (r > maxRank[m]!) maxRank[m] = r;
    if (s.head) inHead[m] = 1;
    for (const b of present) {
      if (r > maxRank[b]!) maxRank[b] = r;
      if (s.head) inHead[b] = 1;
    }
  });

  // 5. bytes: freed by the rules, then the prefix sums for the limit step
  let freedByRetention = 0;
  let headBytes = 0;
  const bucket = new Float64Array(prunable.length + 1);
  for (let b = 0; b < sizes.length; b++) {
    const m = maxRank[b]!;
    if (m === -1) freedByRetention += sizes[b]!;
    else if (m >= 0 && m < prunable.length) bucket[m]! += sizes[b]!;
    if (inHead[b]) headBytes += sizes[b]!;
  }
  // The limit step plans against what the snapshots reference, not against used_bytes: uploads that were never committed
  // are counted there until the GC drops them after a day, and removing history cannot free them.
  let referenced = 0;
  for (let b = 0; b < sizes.length; b++) if (maxRank[b]! !== -2) referenced += sizes[b]!;
  const kept = referenced - freedByRetention;
  freedByRetention = Math.min(freedByRetention, usedBytes);
  const used1 = usedBytes - freedByRetention;
  let k = 0;
  let freedByLimit = 0;
  if (limitBytes !== null && kept > limitBytes) {
    while (k < prunable.length && kept - freedByLimit > limitBytes) {
      freedByLimit += bucket[k]!;
      k++;
    }
    freedByLimit = Math.min(freedByLimit, used1);
  }
  return {
    retentionRemove,
    limitRemove: prunable.slice(0, k).map((s) => s.id),
    freedByRetention,
    freedByLimit,
    usedBytes,
    projectedBytes: Math.max(0, used1 - freedByLimit),
    headBytes,
    snapshotsBefore: snaps.length,
    snapshotsAfter: snaps.length - retentionRemove.length - k,
  };
}

/**
 * Visit every snapshot with the blobs (as indexes) it references: its ref_parent chain's births less the deaths.
 * `evOf`: snapshot -> flat [blobIdx * 2 + dead]. Iterative: chains are thousands deep.
 */
export function walkForest(snaps: ModelSnap[], byId: Map<string, ModelSnap>, evOf: Map<string, number[]>, visit: (s: ModelSnap, present: ReadonlySet<number>) => void): void {
  const isRoot = (s: ModelSnap) => s.ref_base === 1 || !s.ref_parent || !byId.has(s.ref_parent);
  const children = new Map<string, string[]>();
  const roots: string[] = [];
  for (const s of snaps) {
    if (isRoot(s)) roots.push(s.id);
    else {
      const c = children.get(s.ref_parent!);
      if (c) c.push(s.id);
      else children.set(s.ref_parent!, [s.id]);
    }
  }
  const present = new Set<number>();
  // undo entries: b*2 = delete b on exit, b*2+1 = add b back on exit
  type Frame = { undo: number[]; kids: string[]; next: number };
  const enter = (id: string): Frame => {
    const undo: number[] = [];
    const s = byId.get(id)!;
    if (isRoot(s)) {
      // a base: its births are the whole set
      for (const b of present) undo.push(b * 2 + 1);
      present.clear();
    }
    for (const v of evOf.get(id) ?? []) {
      const b = v >> 1;
      if ((v & 1) === 0) {
        if (!present.has(b)) {
          present.add(b);
          undo.push(b * 2);
        }
      } else if (present.delete(b)) undo.push(b * 2 + 1);
    }
    visit(s, present);
    return { undo, kids: children.get(id) ?? [], next: 0 };
  };
  const leave = (f: Frame) => {
    for (let i = f.undo.length - 1; i >= 0; i--) {
      const v = f.undo[i]!;
      if ((v & 1) === 0) present.delete(v >> 1);
      else present.add(v >> 1);
    }
  };
  for (const root of roots) {
    present.clear();
    const stack: Frame[] = [enter(root)];
    while (stack.length) {
      const f = stack[stack.length - 1]!;
      if (f.next < f.kids.length) stack.push(enter(f.kids[f.next++]!));
      else {
        leave(f);
        stack.pop();
      }
    }
  }
}

/** The bytes of one part (a profile's layer) by what becomes of them. */
export interface PartBytes {
  profile_id: string;
  layer: string;
  /** referenced by a current version */
  now: number;
  /** referenced by an older version that stays */
  older: number;
  /** referenced only by the versions in `remove` */
  freeable: number;
}

/**
 * Where the stored bytes are, if the versions in `remove` were deleted. Every blob is counted exactly once (a shared one
 * in the best class that names it), so the parts add up, and `freeable` over all parts is what the deletion frees.
 */
export function partBytes(snaps: ModelSnap[], events: ModelEvent[], remove: ReadonlySet<string>): PartBytes[] {
  const byId = new Map(snaps.map((s) => [s.id, s]));
  const idx = new Map<string, number>();
  const sizes: number[] = [];
  const idxOf = (id: string, size: number): number => {
    let i = idx.get(id);
    if (i === undefined) {
      idx.set(id, (i = sizes.length));
      sizes.push(size);
    } else if (sizes[i] === 0 && size > 0) sizes[i] = size;
    return i;
  };
  const evOf = new Map<string, number[]>();
  for (const e of events) {
    if (!byId.has(e.snapshot_id)) continue;
    const i = idxOf(e.blob_id, e.size);
    let l = evOf.get(e.snapshot_id);
    if (!l) evOf.set(e.snapshot_id, (l = []));
    l.push(i * 2 + (e.dead ? 1 : 0));
  }
  const parts: PartBytes[] = [];
  const partIdx = new Map<string, number>();
  // blob -> part * 3 + class (0 now, 1 older, 2 freeable); the lowest class wins
  const got = new Map<number, number>();
  const manifests = new Map(snaps.map((s) => [s.id, idxOf(s.manifest_blob, s.manifest_size)]));
  walkForest(snaps, byId, evOf, (s, present) => {
    const key = s.profile_id + "\u0000" + s.layer;
    let p = partIdx.get(key);
    if (p === undefined) {
      partIdx.set(key, (p = parts.length));
      parts.push({ profile_id: s.profile_id, layer: s.layer, now: 0, older: 0, freeable: 0 });
    }
    const cls = s.head ? 0 : remove.has(s.id) ? 2 : 1;
    const take = (b: number) => {
      const had = got.get(b);
      if (had === undefined || cls < had % 3) got.set(b, p * 3 + cls);
    };
    take(manifests.get(s.id)!);
    for (const b of present) take(b);
  });
  for (const [b, v] of got) parts[Math.floor(v / 3)]![(["now", "older", "freeable"] as const)[v % 3]!] += sizes[b]!;
  return parts;
}

/** Least-squares slope (bytes per day) of (day, bytes) points; null with fewer than two distinct days. */
export function slopePerDay(points: { day: number; bytes: number }[]): number | null {
  if (points.length < 2) return null;
  const n = points.length;
  const mx = points.reduce((a, p) => a + p.day, 0) / n;
  const my = points.reduce((a, p) => a + p.bytes, 0) / n;
  let sxx = 0;
  let sxy = 0;
  for (const p of points) {
    sxx += (p.day - mx) ** 2;
    sxy += (p.day - mx) * (p.bytes - my);
  }
  return sxx === 0 ? null : sxy / sxx;
}

/** ISO date (UTC) at which `projected` reaches `limit` growing `perDay`, or null (no growth, or more than 5 years out). */
export function fullBy(projected: number, limit: number, perDay: number, now: number): string | null {
  if (!(perDay > 0)) return null;
  const days = projected >= limit ? 0 : Math.ceil((limit - projected) / perDay);
  if (days > 5 * 365) return null;
  return new Date(now + days * DAY).toISOString().slice(0, 10);
}
