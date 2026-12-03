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
}
let toasts: Toast[] = [];
let tid = 0;
const tsubs = new Set<() => void>();
export function toast(text: string, error = false): void {
  const t = { id: ++tid, text, error };
  toasts = [...toasts, t];
  tsubs.forEach((f) => f());
  setTimeout(() => {
    toasts = toasts.filter((x) => x !== t);
    tsubs.forEach((f) => f());
  }, error ? 9000 : 4500);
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

// ---- hash router ----
export interface Route {
  path: string;
  parts: string[];
  query: URLSearchParams;
}
export function parseHash(): Route {
  const raw = location.hash.replace(/^#/, "") || "/";
  const [p, q] = raw.split("?");
  const path = p!.startsWith("/") ? p! : "/" + p;
  return { path, parts: path.split("/").filter(Boolean), query: new URLSearchParams(q ?? "") };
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
export const go = (path: string) => {
  location.hash = path;
};
