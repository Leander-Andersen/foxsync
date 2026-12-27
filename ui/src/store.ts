import { useEffect, useRef, useState } from "preact/hooks";
import type { Backend, LocalBackend, RemoteBackend } from "./backend";
import type { Overview, Session, SyncReport } from "./types";

export let backend: Backend;
export function setBackend(b: Backend): void {
  backend = b;
}
export const local = () => backend as LocalBackend;
export const remote = () => backend as RemoteBackend;
export const isLocal = () => backend.mode === "local";

// ---- browser session (remote mode) ----
let sess: Session | null = null;
export function setSession(s: Session | null): void {
  sess = s;
}
export const session = () => sess;
export const isAdmin = () => sess?.is_admin === true;

// ---- overview store (shared by every page; refreshed on a timer while visible) ----
interface OvState {
  data: Overview | null;
  error: Error | null;
  loading: boolean;
  /** when the data was last loaded successfully (unix ms) */
  updatedAt: number | null;
}
let ov: OvState = { data: null, error: null, loading: true, updatedAt: null };
const subs = new Set<() => void>();
const emit = () => subs.forEach((f) => f());
let inflight: Promise<void> | null = null;

export function refresh(): Promise<void> {
  if (inflight) return inflight;
  ov = { ...ov, loading: true };
  emit();
  inflight = (async () => {
    try {
      const data = await backend.overview();
      ov = { data, error: null, loading: false, updatedAt: Date.now() };
    } catch (e) {
      ov = { data: ov.data, error: e as Error, loading: false, updatedAt: ov.updatedAt };
    } finally {
      inflight = null;
      emit();
    }
  })();
  return inflight;
}

let polling = false;
export function startPolling(): void {
  if (polling) return;
  polling = true;
  refresh();
  setInterval(() => {
    if (document.visibilityState === "visible") refresh();
  }, 20_000);
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") refresh();
  });
}

export function useOverview(): OvState & { reload: () => Promise<void> } {
  const [, force] = useState(0);
  useEffect(() => {
    const f = () => force((n) => n + 1);
    subs.add(f);
    return () => void subs.delete(f);
  }, []);
  return { ...ov, reload: refresh };
}

// ---- clock tick: relative times ("3 min ago") re-render every 30 s without refetching anything ----
let nowMs = Date.now();
const nsubs = new Set<() => void>();
let nowTimer: ReturnType<typeof setInterval> | null = null;
export const NOW_TICK_MS = 30_000;
export function useNow(): number {
  const [, force] = useState(0);
  useEffect(() => {
    const f = () => force((n) => n + 1);
    nsubs.add(f);
    nowMs = Date.now();
    if (!nowTimer)
      nowTimer = setInterval(() => {
        nowMs = Date.now();
        nsubs.forEach((g) => g());
      }, NOW_TICK_MS);
    return () => {
      nsubs.delete(f);
      if (nsubs.size === 0 && nowTimer) {
        clearInterval(nowTimer);
        nowTimer = null;
      }
    };
  }, []);
  return nowMs;
}

// ---- generic async data ----
export function useAsync<T>(fn: () => Promise<T>, deps: unknown[]): { data: T | null; error: Error | null; loading: boolean; updatedAt: number | null; reload: () => void } {
  const [state, set] = useState<{ data: T | null; error: Error | null; loading: boolean; updatedAt: number | null }>({ data: null, error: null, loading: true, updatedAt: null });
  const [tick, setTick] = useState(0);
  const seq = useRef(0);
  useEffect(() => {
    const my = ++seq.current;
    set((s) => ({ ...s, loading: true, error: null }));
    fn().then(
      (data) => my === seq.current && set({ data, error: null, loading: false, updatedAt: Date.now() }),
      (error) => my === seq.current && set((s) => ({ data: s.data, error, loading: false, updatedAt: s.updatedAt })),
    );
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, tick]);
  return { ...state, reload: () => setTick((t) => t + 1) };
}

// ---- last sync results (kept on the page, not only in a toast) ----
const reports = new Map<string, SyncReport>();
const rsubs = new Set<() => void>();
/** scope: "all" or a logical profile id */
export function setReport(r: SyncReport): void {
  reports.set(r.scope, r);
  rsubs.forEach((f) => f());
}
export function useReport(scope: string): SyncReport | undefined {
  const [, force] = useState(0);
  useEffect(() => {
    const f = () => force((n) => n + 1);
    rsubs.add(f);
    return () => void rsubs.delete(f);
  }, []);
  return reports.get(scope);
}

// ---- toasts ----
export interface Toast {
  id: number;
  text: string;
  error: boolean;
  /** a button next to the text; pressing it also closes the message */
  action?: { label: string; run: () => void };
}
let toasts: Toast[] = [];
let tid = 0;
const tsubs = new Set<() => void>();
const MAX_TOASTS = 3;
const timers = new Map<number, ReturnType<typeof setTimeout>>();
function notify(): void {
  tsubs.forEach((f) => f());
}
export function dismissToast(id: number): void {
  clearTimeout(timers.get(id));
  timers.delete(id);
  toasts = toasts.filter((x) => x.id !== id);
  notify();
}
/** Successes fade after a few seconds; errors stay until dismissed. An identical message already on screen is not stacked again (its timer restarts); at most three show at once. */
/** sticky: a message that is shown once and asks for something stays until it is dismissed (errors always do). */
export function toast(text: string, error = false, sticky = error, action?: Toast["action"]): void {
  const same = toasts.find((x) => x.text === text && x.error === error);
  if (same) {
    clearTimeout(timers.get(same.id));
    same.action = action;
    if (!sticky) timers.set(same.id, setTimeout(() => dismissToast(same.id), 4500));
    return;
  }
  const t = { id: ++tid, text, error, action };
  toasts = [...toasts, t];
  while (toasts.length > MAX_TOASTS) dismissToast(toasts[0]!.id); // oldest goes first
  if (!sticky) timers.set(t.id, setTimeout(() => dismissToast(t.id), 4500));
  notify();
}
export function useToasts(): Toast[] {
  const [, force] = useState(0);
  useEffect(() => {
    const f = () => force((n) => n + 1);
    tsubs.add(f);
    return () => void tsubs.delete(f);
  }, []);
  return toasts;
}

// ---- a page that asks before it is left ----
let leaveGuard: ((to: string) => boolean) | null = null;
let guardedAt = "";
const pathOf = (hash: string) => hash.split("?")[0];
/**
 * While set, going to another page first asks `may` (false: stay, and `may` shows its question). Only changes of the
 * address inside this app: closing or reloading the tab does not pass here.
 */
export function guardLeave(may: ((to: string) => boolean) | null): void {
  leaveGuard = may;
  if (may) guardedAt = location.hash;
}
// registered when this module loads, so before any page listens: a refused change reaches nobody
if (typeof addEventListener === "function")
  addEventListener("hashchange", (e) => {
    if (!leaveGuard) return;
    const to = location.hash;
    if (pathOf(to) === pathOf(guardedAt)) {
      guardedAt = to;
      return;
    }
    if (leaveGuard(to)) return;
    e.stopImmediatePropagation();
    history.pushState(null, "", guardedAt);
  });

// ---- hash router ----
export interface Route {
  path: string;
  parts: string[];
  query: URLSearchParams;
}
export function parseHash(): Route {
  const raw = location.hash.replace(/^#/, "") || "/";
  const at = raw.indexOf("?");
  const p = at < 0 ? raw : raw.slice(0, at);
  const path = p.startsWith("/") ? p : "/" + p;
  return { path, parts: path.split("/").filter(Boolean), query: new URLSearchParams(at < 0 ? "" : raw.slice(at + 1)) };
}
export function useRoute(): Route {
  const [r, set] = useState<Route>(parseHash());
  useEffect(() => {
    const f = () => set(parseHash());
    addEventListener("hashchange", f);
    return () => removeEventListener("hashchange", f);
  }, []);
  return r;
}
/**
 * Keeps search text and filters in the address (`#/admin/accounts?q=ann`), so back and reload keep them. An empty value
 * leaves the address. The current history entry is replaced: typing does not fill the back button.
 */
export function setQuery(values: Record<string, string | null | undefined>): void {
  const { path, query } = parseHash();
  for (const [k, v] of Object.entries(values)) {
    if (v) query.set(k, v);
    else query.delete(k);
  }
  const q = query.toString();
  location.replace("#" + path + (q ? "?" + q : ""));
}
export const go = (path: string) => {
  location.hash = path;
};
