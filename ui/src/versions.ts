// The list of earlier versions of a profile. A profile is saved in layers (what its browsers share, and one per
// browser), each with its own history; what a person calls a version is what one computer saved at one moment.
import type { Layer, Snapshot } from "./types";

export interface Saved {
  layer: Layer;
  s: Snapshot;
}
export interface Version {
  /** the moment: the newest of its parts (server time) */
  at: number;
  device: string;
  parts: Saved[];
}

/** The parts of one sync are saved within seconds of each other. */
export const SAME_SYNC_MS = 60_000;

export interface LayerPages {
  items: Snapshot[];
  /** there are older ones that were not asked for yet */
  more: boolean;
}

/**
 * Newest first. While a layer has older versions that were not loaded, the list stops at that layer's oldest loaded
 * one: anything older would lack it.
 */
export function versions(layers: Partial<Record<Layer, LayerPages>>): { list: Version[]; more: boolean } {
  const all: Saved[] = [];
  let cut = 0;
  let more = false;
  for (const [layer, p] of Object.entries(layers) as [Layer, LayerPages][]) {
    for (const s of p.items) all.push({ layer, s });
    if (p.more && p.items.length) {
      more = true;
      cut = Math.max(cut, p.items[p.items.length - 1]!.created_at);
    }
  }
  all.sort((a, b) => b.s.created_at - a.s.created_at || b.s.id.localeCompare(a.s.id));
  const list: Version[] = [];
  for (const x of all) {
    if (x.s.created_at < cut) break;
    const last = list[list.length - 1];
    if (last && last.parts[0]!.s.device_id === x.s.device_id && last.at - x.s.created_at <= SAME_SYNC_MS && !last.parts.some((p) => p.layer === x.layer)) last.parts.push(x);
    else list.push({ at: x.s.created_at, device: x.s.device_name ?? "a computer that was removed", parts: [x] });
  }
  return { list, more };
}

/**
 * What each layer goes back to for the moment at: its newest version saved at or before it. A layer that had nothing
 * then is in kept (it stays as it is); one whose older versions are not loaded is in neither.
 */
export function partsAt(layers: Partial<Record<Layer, LayerPages>>, at: number): { parts: Saved[]; kept: Layer[] } {
  const parts: Saved[] = [];
  const kept: Layer[] = [];
  for (const [layer, p] of Object.entries(layers) as [Layer, LayerPages][]) {
    const s = p.items.find((x) => x.created_at <= at);
    if (s) parts.push({ layer, s });
    else if (!p.more) kept.push(layer);
  }
  return { parts, kept };
}

const DAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
const MONTHS = ["January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"];

/** "Today", "Yesterday", "Monday 21 December" (with the year when it is another one), in local time. */
export function dayName(ms: number, now = Date.now()): string {
  const d = new Date(ms);
  const n = new Date(now);
  const day = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
  const back = Math.round((day(n) - day(d)) / 86_400_000);
  if (back === 0) return "Today";
  if (back === 1) return "Yesterday";
  return `${DAYS[d.getDay()]} ${d.getDate()} ${MONTHS[d.getMonth()]}${d.getFullYear() === n.getFullYear() ? "" : " " + d.getFullYear()}`;
}

export const timeOfDay = (ms: number) => {
  const d = new Date(ms);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
};
