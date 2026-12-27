import type { DeviceInfo, Enrollment, Overview, ProfileInfo, VariantInfo } from "./types";

const familyName = (f: string) => ({ firefox: "Firefox", waterfox: "Waterfox", chromium: "Chromium", chrome: "Chrome", brave: "Brave", vivaldi: "Vivaldi", edge: "Edge" } as Record<string, string>)[f] ?? f;

export const STALE_DAYS = 14;
const DAY = 86_400_000;

export type VState = "conflict" | "guard" | "pending" | "never" | "open" | "synced";
export interface VRow {
  device: DeviceInfo;
  v: VariantInfo;
  state: VState;
}

// The overview's line when nothing needs attention: "in sync" only when no computer has changes waiting to apply
// (waiting changes are no problem, they apply by themselves, but "nothing waiting" would then be untrue).
export function calmLine(rows: VRow[][]): { title: string; text: string } {
  if (rows.some((r) => r.some((x) => x.state === "pending")))
    return { title: "No conflicts.", text: "Changes from another computer wait for a browser to close or for the next sync; they apply by themselves." };
  return { title: "Everything is in sync.", text: "No conflicts, nothing waiting, every device checked in recently." };
}

export function variantState(v: VariantInfo): VState {
  if (v.conflicts > 0) return "conflict";
  if (v.guard?.flagged) return "guard";
  if (v.pending_remote) return "pending";
  if (!v.last_push_at) return "never";
  if (v.in_use) return "open";
  return "synced";
}

export type Tone = "ok" | "warn" | "bad" | "info" | "neutral";
export interface StateInfo {
  level: Tone;
  /** short plain label; "Synced <time>" is built by the view from this plus the last upload */
  label: string;
  /** one sentence for the tooltip */
  tip: string;
}
/** What each per-browser state means, in words a person would use. */
export function stateInfo(v: VariantInfo, state: VState): StateInfo {
  switch (state) {
    case "conflict":
      return { level: "bad", label: "Conflicts to review", tip: "Both sides changed the same thing. foxsync kept one version and saved the other; open Conflicts to choose." };
    case "guard":
      return { level: "bad", label: "Opened in the wrong browser", tip: "This profile was last opened by the other browser than the one it is linked to. foxsync restores the browser-specific files when that browser closes." };
    case "pending":
      return v.in_use
        ? { level: "warn", label: "Waiting for browser to close", tip: "Changes from another computer are ready. They are applied as soon as the browser using this profile is closed." }
        : { level: "warn", label: "Changes waiting to apply", tip: "Changes from another computer are ready and are applied on the next sync of this computer." };
    case "never":
      return { level: "warn", label: "Not uploaded yet", tip: "This computer has not uploaded this profile yet. It does so on its next sync." };
    case "open":
      return { level: "info", label: "Browser open", tip: "The browser is running with this profile. foxsync uploads on a timer and does a final sync when the browser closes." };
    default:
      return { level: "ok", label: "In sync", tip: "This computer has uploaded its latest changes and has applied everything from the other computers." };
  }
}

export function liveDevices(ov: Overview): DeviceInfo[] {
  return ov.devices.filter((d) => !d.revoked_at);
}

export function variantRows(ov: Overview, pid: string): VRow[] {
  const rows: VRow[] = [];
  for (const d of liveDevices(ov)) {
    for (const v of d.variants) if (v.profile_id === pid) rows.push({ device: d, v, state: variantState(v) });
  }
  const rank = (f: string) => (f === "firefox" ? 0 : 1);
  rows.sort((a, b) => rank(a.v.family) - rank(b.v.family) || a.device.name.localeCompare(b.device.name));
  return rows;
}

/** Account keys the device does not hold. Without account info: nothing known to be missing. */
/**
 * Whether this computer may be the only one with a key of the account, so that removing it can leave the synced copy
 * unreadable without the recovery key. Only what another computer has said itself counts; unknown is "maybe".
 */
export function maybeOnlyKey(ov: Overview, d: DeviceInfo): boolean {
  const all = ov.account?.key_ids ?? [];
  const its = new Set([...(d.key_ids ?? []), ...(d.proven_key_ids ?? [])]);
  // it said itself that it has none
  const mine = its.size ? all.filter((k) => its.has(k)) : d.keys_reported_at ? [] : all;
  return mine.some((k) => !ov.devices.some((o) => o.id !== d.id && !o.revoked_at && !!o.keys_reported_at && (o.proven_key_ids ?? []).includes(k)));
}

/** The keys a computer was sent and has not shown to use yet: the check code still has to be typed there. */
export function awaitingCode(d: DeviceInfo): string[] {
  if (d.revoked_at || d.proven_key_ids === undefined || d.last_sync_at) return [];
  return (d.key_ids ?? []).filter((k) => !d.proven_key_ids!.includes(k));
}

export function missingKeys(ov: Overview, d: DeviceInfo): string[] {
  const all = ov.account?.key_ids ?? [];
  const have = new Set(d.key_ids ?? []);
  return all.filter((k) => !have.has(k));
}

export type Level = "ok" | "warn" | "bad";
export interface Health {
  level: Level;
  label: string;
  tip: string;
}

export function health(rows: VRow[], p: ProfileInfo): Health {
  if (rows.some((r) => r.state === "conflict")) return { level: "bad", label: "Conflicts to review", tip: "At least one computer reports conflicts: both sides changed the same thing." };
  if (rows.some((r) => r.state === "guard")) return { level: "bad", label: "Opened in the wrong browser", tip: "A computer opened this profile in the other browser than the one it is linked to." };
  if (rows.some((r) => r.state === "pending")) return { level: "warn", label: "Changes waiting to apply", tip: "Changes from another computer are ready and wait for the next sync or for a browser to close." };
  const never = Object.values(p.layers).every((l) => !l.head);
  if (never) return { level: "warn", label: "Nothing uploaded yet", tip: "No computer has uploaded this profile to the server yet." };
  if (rows.length === 0) return { level: "warn", label: "No computer reports it", tip: "The profile exists on the server but no computer has reported having it linked. Computers report after their next sync." };
  if (rows.some((r) => r.state === "never")) return { level: "warn", label: "A computer has not uploaded yet", tip: "At least one computer has this profile linked but has not uploaded it yet." };
  return { level: "ok", label: "In sync", tip: "Every computer that has this profile has uploaded and applied the latest changes." };
}

/** What the overview knows about a profile beyond its rows. */
export interface CardContext {
  /** this computer does not have the profile's key */
  locked?: boolean;
  /** the folder here is not linked to the restored profile */
  unlinked?: boolean;
  /** syncing is paused: on this computer, or for the whole account */
  paused?: "here" | "account" | null;
  now?: number;
}

const onComputers = (n: number) => `on ${n} computer${n === 1 ? "" : "s"}`;
const computersIn = (rows: VRow[], state: VState) => new Set(rows.filter((r) => r.state === state).map((r) => r.device.id)).size;

/** Whole days since a computer was last seen, when that is long enough to be worth saying. */
export function staleDays(d: DeviceInfo, now = Date.now()): number | null {
  return d.last_seen_at && now - d.last_seen_at > STALE_DAYS * DAY ? Math.floor((now - d.last_seen_at) / DAY) : null;
}

const computers = (rows: VRow[]) => new Set(rows.map((r) => r.device.id)).size;

/** Days unseen of each computer of the profile that is away. */
function awayDays(rows: VRow[], now = Date.now()): number[] {
  const out = new Map<string, number>();
  for (const r of rows) {
    const days = staleDays(r.device, now);
    if (days !== null) out.set(r.device.id, days);
  }
  return [...out.values()];
}

/**
 * What a card says, without warning, when some but not all of its computers are away. The "need attention" list
 * already names them. Null when none or all are (all: a state of its own, see cardStates).
 */
export function awayNote(rows: VRow[], now = Date.now()): string | null {
  const away = awayDays(rows, now);
  if (!away.length || away.length === computers(rows)) return null;
  return away.length === 1 ? `1 computer away for ${away[0]} days` : `${away.length} computers away`;
}

/**
 * Everything a closed profile card has to say, worst first. Never empty: "In sync" only when nothing else holds.
 * Built on health(); adds what is not a property of the computers' reports alone.
 */
export function cardStates(rows: VRow[], p: ProfileInfo, ctx: CardContext = {}): Health[] {
  const bad: Health[] = [];
  const warn: Health[] = [];
  const conflicts = computersIn(rows, "conflict");
  if (conflicts) bad.push({ level: "bad", label: `Conflict ${onComputers(conflicts)}`, tip: "Both sides changed the same thing. Open Conflicts to choose." });
  const wrong = computersIn(rows, "guard");
  if (wrong) bad.push({ level: "bad", label: `Opened in the wrong browser ${onComputers(wrong)}`, tip: "A computer opened this profile in the other browser than the one it is linked to." });
  if (ctx.locked) warn.push({ level: "warn", label: "Locked here", tip: "This computer does not have the key of this profile, so it is skipped here." });
  if (ctx.unlinked) warn.push({ level: "warn", label: "Not linked on this computer", tip: "This profile was deleted and restored. The folder here is not linked to it any more: press Link again above." });
  if (ctx.paused)
    warn.push({
      level: "warn",
      label: ctx.paused === "here" ? "Paused on this computer" : "Paused",
      tip: ctx.paused === "here" ? "Nothing is uploaded or downloaded on this computer until you resume." : "Syncing is paused for the whole account.",
    });
  // one computer that is away is no problem of the profile (awayNote); with all of them away nothing is synced
  const away = awayDays(rows, ctx.now);
  if (away.length && away.length === computers(rows)) {
    const days = Math.min(...away);
    warn.push({ level: "warn", label: `No computer seen for ${days} days`, tip: "Nothing of this profile is being synced." });
  }
  const h = health(rows, p);
  // conflicts and the wrong browser are counted above
  if (h.level === "warn" && !ctx.unlinked) warn.push(h);
  const out = [...bad, ...warn];
  return out.length ? out : [{ level: "ok", label: "In sync", tip: "Every computer that has this profile has uploaded and applied the latest changes." }];
}

/** The one worst state over all computers of a profile. */
export function worstState(rows: VRow[], p: ProfileInfo, ctx: CardContext = {}): Health {
  return cardStates(rows, p, ctx)[0]!;
}

export interface Problem {
  id: string;
  level: "bad" | "warn" | "info";
  title: string;
  detail: string;
  href?: string;
  action?: string;
}

export function problems(ov: Overview, awaitingKeyIds?: Set<string>, now = Date.now()): Problem[] {
  const out: Problem[] = [];
  const name = new Map(ov.profiles.map((p) => [p.id, p.name]));
  const conf = new Map<string, { max: number; devs: Set<string> }>();
  for (const d of liveDevices(ov)) {
    for (const v of d.variants) {
      if (!name.has(v.profile_id)) continue;
      const pn = name.get(v.profile_id)!;
      if (v.conflicts > 0) {
        const c = conf.get(v.profile_id) ?? { max: 0, devs: new Set<string>() };
        c.max = Math.max(c.max, v.conflicts);
        c.devs.add(d.name);
        conf.set(v.profile_id, c);
      }
      if (v.guard?.flagged)
        out.push({
          id: `g:${d.id}:${v.profile_id}:${v.family}`,
          level: "bad",
          title: `"${pn}" was opened with the wrong browser on ${d.name}`,
          detail: `The ${v.family} profile was last opened by ${v.guard.opened_by ?? "the other browser"}. ${v.guard.restored ? "foxsync already restored the browser-specific files." : "foxsync restores the browser-specific files when that browser closes."} To use it safely in both browsers, open the profile and press "Add to ${v.guard.opened_by === "waterfox" ? "Waterfox" : v.guard.opened_by === "firefox" ? "Firefox" : "the other browser"}".`,
          href: `#/profile/${v.profile_id}`,
          action: "Open profile",
        });
    }
  }
  for (const [pid, c] of conf)
    out.push({
      id: `c:${pid}`,
      level: "bad",
      title: `${c.max} conflict${c.max === 1 ? "" : "s"} in "${name.get(pid)}"`,
      detail: `Both sides changed the same thing. foxsync kept one and saved the other. Reported by ${[...c.devs].join(", ")}.`,
      href: `#/conflicts`,
      action: "Review",
    });
  for (const d of liveDevices(ov)) {
    const miss = missingKeys(ov, d);
    if (miss.length > 0 && (!awaitingKeyIds || awaitingKeyIds.has(d.id) || awaitingKeyIds.size === 0)) {
      const none = (d.key_ids ?? []).length === 0;
      out.push({
        id: `k:${d.id}`,
        level: "warn",
        title: none ? `${d.name} is approved but has no encryption key yet` : `${d.name} is missing ${miss.length} of the account's ${(ov.account?.key_ids.length ?? 0) === 1 ? "1 encryption key" : (ov.account?.key_ids.length ?? 0) + " encryption keys"}`,
        detail: none
          ? "It cannot read or upload anything until an already unlocked device shares the key, or you enter the recovery key in the foxsync app on it (Account, Enter recovery key). If it synced this account before, look for Keys waiting for a check on the Account page."
          : "Profiles encrypted with the missing key are skipped on this device until an unlocked device shares it.",
        href: "#/devices",
        action: "Devices",
      });
    }
    if (d.last_seen_at && now - d.last_seen_at > STALE_DAYS * DAY)
      out.push({
        id: `s:${d.id}`,
        level: "warn",
        title: `Do you still use ${d.name}? It has been away for ${Math.floor((now - d.last_seen_at) / DAY)} days.`,
        detail: "If not, remove it from your account.",
        href: `#/devices/${encodeURIComponent(d.id)}`,
        action: ov.local ? "Open it" : "Remove it",
      });
  }
  for (const l of ov.local ?? []) {
    if (!name.has(l.logical_id)) continue;
    const pn = name.get(l.logical_id)!;
    const b = familyName(l.family);
    if (l.join)
      out.push({
        id: `j:${l.path}`,
        level: "warn",
        title: l.in_use ? `Waiting for ${b} to close to join the synced profile "${pn}"` : `Joining the synced profile "${pn}"`,
        detail: `This ${b} profile ("${l.local_name}") was linked to a synced profile that already has data. foxsync ${l.join === "merge" ? "keeps both sides and records conflicts" : "replaces this profile's files with the synced copy"} by itself as soon as ${b} is closed, after taking a backup.`,
        href: `#/profile/${l.logical_id}`,
        action: "Open profile",
      });
    else if (l.bookmarks_pending)
      out.push({
        id: `b:${l.path}`,
        level: "info",
        title: `Bookmarks of "${pn}" are added after ${b} has started once`,
        detail: `This ${b} profile has no bookmarks database yet. Start ${b} with it once and close it: foxsync then adds the synced bookmarks by itself, after a backup.`,
        href: `#/profile/${l.logical_id}`,
        action: "Open profile",
      });
    // lines starting "containers: " are about add-ons and container numbers, not about a file
    const unread = l.skipped?.filter((w) => !w.startsWith("containers: ")) ?? [];
    if (unread.length > 0)
      out.push({
        id: `s:${l.path}`,
        level: "warn",
        title: `Some files of "${pn}" could not be read`,
        detail: `${unread.join("; ")}. The rest of the profile still syncs and the previous version of each file is kept.`,
        href: `#/profile/${l.logical_id}`,
        action: "Open profile",
      });
    if (l.skipped?.some((w) => w.startsWith("containers: ")))
      out.push({
        id: `c:${l.path}`,
        level: "info",
        title: `Containers of "${pn}": check add-on site assignments`,
        detail: "Site assignments of add-ons may open in another container on this computer.",
        href: `#/profile/${l.logical_id}`,
        action: "Open profile",
      });
  }
  const needs = ov.keys?.needs ?? [];
  if (needs.length > 0)
    out.push({
      id: "needkey",
      level: "warn",
      title: `${needs.length === 1 ? "1 profile needs" : needs.length + " profiles need"} a key this computer does not have`,
      detail: `${needs.map((n) => n.name).join(", ")}. They are skipped here until an unlocked device shares the key (Devices, Share key) or you enter its recovery key.`,
      href: "#/account?enter=key",
      action: "Enter recovery key",
    });
  for (const e of ov.enrollments) out.push(enrollProblem(e));
  const rank = { bad: 0, warn: 1, info: 2 } as const;
  out.sort((a, b) => rank[a.level] - rank[b.level]);
  return out;
}

function enrollProblem(e: Enrollment): Problem {
  return {
    id: `e:${e.user_code}`,
    level: "warn",
    title: `${e.name} wants to join (code ${e.user_code})`,
    detail: "Compare the code with the one on that computer's setup page, then approve or deny.",
    href: `#/enroll?code=${encodeURIComponent(e.user_code)}`,
    action: "Review",
  };
}

/** How many live profiles are not simply "in sync" (conflicts, waiting changes, never uploaded...). Drives the tab title. */
export function attentionCount(ov: Overview): number {
  return ov.profiles.filter((p) => !p.deleted_at && health(variantRows(ov, p.id), p).level !== "ok").length;
}

/** The browser tab title: "(2) foxsync" while profiles need attention, plain "foxsync" otherwise. */
export function tabTitle(n: number): string {
  return n > 0 ? `(${n}) foxsync` : "foxsync";
}

export function lastSync(rows: VRow[]): number | null {
  let t: number | null = null;
  for (const r of rows) if (r.v.last_push_at && (t === null || r.v.last_push_at > t)) t = r.v.last_push_at;
  return t;
}

export type SortKey = "name" | "sync" | "status";
const LEVEL_RANK = { bad: 0, warn: 1, ok: 2 } as const;
/** Name: A to Z. Last sync: newest first, never last. Status: problems first, then by name. */
export function sortProfiles<T extends { p: ProfileInfo; rows: VRow[]; level?: Level }>(list: T[], by: SortKey): T[] {
  const byName = (a: T, b: T) => a.p.name.localeCompare(b.p.name, undefined, { sensitivity: "base" });
  const out = [...list];
  if (by === "sync") out.sort((a, b) => (lastSync(b.rows) ?? 0) - (lastSync(a.rows) ?? 0) || byName(a, b));
  else if (by === "status") out.sort((a, b) => LEVEL_RANK[a.level ?? health(a.rows, a.p).level] - LEVEL_RANK[b.level ?? health(b.rows, b.p).level] || byName(a, b));
  else out.sort(byName);
  return out;
}
