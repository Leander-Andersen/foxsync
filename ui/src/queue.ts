import { useEffect, useState } from "preact/hooks";
import { familyName } from "./format";
import { local, refresh, toast } from "./store";
import type { Family, JobState } from "./types";

// A client-side queue for "Add <profile> to <browser>" (CLI: foxsync variant create). The jobs write the same
// profiles.ini / Profile Groups store, so they run one after another, in the order they were queued. The queue
// lives in the page: a reload forgets the waiting items (the agent has no list-jobs endpoint), but a job that
// is already running goes on in the agent.

export type QState = "waiting" | "working" | "done" | "failed";
export interface QItem {
  id: number;
  logicalId: string;
  name: string;
  family: Family;
  state: QState;
  /** the latest progress line of a running job */
  line: string;
  error?: string;
}

let items: QItem[] = [];
let seq = 0;
let finished = 0;
let running = false;
const subs = new Set<() => void>();
const emit = () => subs.forEach((f) => f());
const upd = (id: number, patch: Partial<QItem>) => {
  items = items.map((i) => (i.id === id ? { ...i, ...patch } : i));
  emit();
};

export const isActive = (i: QItem) => i.state === "waiting" || i.state === "working";

/** Queues the add and starts the worker. Returns false when the same profile + browser is already queued or running. */
export function enqueueAdd(logicalId: string, name: string, family: Family): boolean {
  if (items.some((i) => i.logicalId === logicalId && i.family === family && isActive(i))) return false;
  // a failed or finished earlier try for the same pair is replaced by the new one
  items = items.filter((i) => !(i.logicalId === logicalId && i.family === family));
  items = [...items, { id: ++seq, logicalId, name, family, state: "waiting", line: "" }];
  emit();
  void pump();
  return true;
}

export function retryItem(id: number): void {
  const i = items.find((x) => x.id === id);
  if (!i || i.state !== "failed") return;
  upd(id, { state: "waiting", line: "", error: undefined });
  void pump();
}

/** Cancels an item that has not started; removes a finished or failed one from the list. A running one stays. */
export function removeItem(id: number): void {
  const i = items.find((x) => x.id === id);
  if (!i || i.state === "working") return;
  items = items.filter((x) => x.id !== id);
  emit();
}

export function clearFinished(): void {
  items = items.filter(isActive);
  emit();
}

async function pump(): Promise<void> {
  if (running) return;
  running = true;
  try {
    for (;;) {
      const next = items.find((i) => i.state === "waiting");
      if (!next) break;
      upd(next.id, { state: "working", line: "Starting…" });
      try {
        await local().job("variant", { logical_id: next.logicalId, family: next.family }, (j: JobState) => {
          const l = j.progress[j.progress.length - 1];
          if (l) upd(next.id, { line: l });
        });
        upd(next.id, { state: "done", line: "" });
        toast(`"${next.name}" now exists in ${familyName(next.family)} too.`);
      } catch (e: any) {
        upd(next.id, { state: "failed", line: "", error: String(e?.message ?? e) });
        toast(`Could not add "${next.name}" to ${familyName(next.family)}: ${String(e?.message ?? e)}`, true);
      }
      finished++;
      emit();
      await refresh();
    }
  } finally {
    running = false;
  }
}

function useSub(): void {
  const [, force] = useState(0);
  useEffect(() => {
    const f = () => force((n) => n + 1);
    subs.add(f);
    return () => void subs.delete(f);
  }, []);
}
export function useQueue(): QItem[] {
  useSub();
  return items;
}
/** Counts finished jobs (done or failed): put it in a useAsync's deps to reload local data after each one. */
export function useQueueFinished(): number {
  useSub();
  return finished;
}
/** The add of this profile in this browser is waiting or running (null when not). */
export function useQueued(logicalId: string, family: Family): QItem | null {
  useSub();
  return items.find((i) => i.logicalId === logicalId && i.family === family && isActive(i)) ?? null;
}
