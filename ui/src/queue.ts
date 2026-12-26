import { useEffect, useState } from "preact/hooks";
import { familyName } from "./format";
import { local, refresh, toast } from "./store";
import type { Family, QueueItemDto } from "./types";

// "Add <profile> to <browser>" (CLI: foxsync variant create). The queue lives in the agent (localui/addqueue.go), not
// in this page: a reload, or a second window, shows the same list with the same progress. The page keeps a copy,
// shows a new item at once and polls the agent while anything is waiting or running. The jobs write the same
// profiles.ini / Profile Groups store, so the agent runs them one after another, in the order they were queued.

export type QState = QueueItemDto["state"];
export interface QItem {
  id: number;
  logicalId: string;
  name: string;
  family: Family;
  state: QState;
  /** the latest progress line of a running job */
  line: string;
  error?: string;
  notes?: string[];
}

let items: QItem[] = [];
let finished = 0;
let loaded = false;
let timer: ReturnType<typeof setTimeout> | null = null;
let tmpId = 0;
const subs = new Set<() => void>();
const emit = () => subs.forEach((f) => f());

export const isActive = (i: QItem) => i.state === "waiting" || i.state === "working";

const fromDto = (d: QueueItemDto): QItem => ({ id: d.id, logicalId: d.logical_id, name: d.name, family: d.family, state: d.state, line: d.line, error: d.error, notes: d.notes });

/** Reads the agent's queue, tells the user what finished since the last read, and keeps polling while work is left. */
export async function syncQueue(): Promise<void> {
  if (timer) clearTimeout(timer);
  timer = null;
  try {
    const r = await local().queueList();
    const next = r.items.map(fromDto);
    const before = new Map(items.map((i) => [i.id, i.state]));
    // no toasts for what was already finished when the page loaded
    if (loaded) {
      for (const i of next) {
        const was = before.get(i.id);
        if (was && (was === "waiting" || was === "working")) {
          if (i.state === "done") toast(`"${i.name}" now exists in ${familyName(i.family)} too.`);
          else if (i.state === "failed") toast(`Could not add "${i.name}" to ${familyName(i.family)}: ${i.error ?? ""}`, true);
        }
      }
    }
    const moved = loaded && r.finished !== finished;
    items = next;
    finished = r.finished;
    loaded = true;
    emit();
    if (moved) await refresh(); // a job ended: the local lists change
  } catch {
    // the agent may be restarting: try again below
  }
  if (items.some(isActive)) timer = setTimeout(() => void syncQueue(), 600);
}

/** Queues the add and starts it. Returns false when the same profile + browser is already queued or running. */
export function enqueueAdd(logicalId: string, name: string, family: Family): boolean {
  if (items.some((i) => i.logicalId === logicalId && i.family === family && isActive(i))) return false;
  // shown at once; the next read from the agent replaces it with the real entry
  items = [...items.filter((i) => !(i.logicalId === logicalId && i.family === family)), { id: --tmpId, logicalId, name, family, state: "waiting", line: "" }];
  emit();
  void local()
    .queueAdd(logicalId, name, family)
    .catch((e: any) => toast(`Could not queue "${name}": ${String(e?.message ?? e)}`, true))
    .finally(() => void syncQueue());
  return true;
}

export function retryItem(id: number): void {
  const i = items.find((x) => x.id === id);
  if (!i || i.state !== "failed") return;
  void local().queueRetry(id).finally(() => void syncQueue());
}

/** Cancels an item that has not started; removes a finished or failed one from the list. A running one stays. */
export function removeItem(id: number): void {
  const i = items.find((x) => x.id === id);
  if (!i || i.state === "working") return;
  items = items.filter((x) => x.id !== id);
  emit();
  void local().queueRemove(id).finally(() => void syncQueue());
}

export function clearFinished(): void {
  items = items.filter(isActive);
  emit();
  void local().queueClear().finally(() => void syncQueue());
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
