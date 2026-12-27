// The backup settings in words (DESIGN section 97). No screen here, so the sentences stay in one place.
import type { Rules, Source } from "../../../adminapi/backup";
import { bytes, plural } from "../../../format";

export const GIB = 1024 ** 3;

/** The six rules in the order they run, with the label of their number field. */
export const FIELDS = [
  ["keep_last", "Newest versions", "version", "versions"],
  ["keep_hourly", "One an hour, for hours", "hour", "hours"],
  ["keep_daily", "One a day, for days", "day", "days"],
  ["keep_weekly", "One a week, for weeks", "week", "weeks"],
  ["keep_monthly", "One a month, for months", "month", "months"],
  ["keep_yearly", "One a year, for years", "year", "years"],
] as const;

/** "Keeps the newest 10 versions, then one a day for 14 more days." Every rule off keeps everything. */
export function rulesSentence(r: Rules): string {
  const parts: string[] = [];
  if (r.keep_last > 0) parts.push(r.keep_last === 1 ? "the newest version" : `the newest ${r.keep_last} versions`);
  for (const [k, , one, many] of FIELDS.slice(1)) {
    const n = r[k];
    if (n <= 0) continue;
    const more = parts.length ? " more" : "";
    parts.push(`one ${one === "hour" ? "an" : "a"} ${one} for ${n}${more} ${n === 1 ? one : many}`);
  }
  if (parts.length === 0) return "Keeps every version.";
  return "Keeps " + parts.join(", then ") + ".";
}

/** The exact numbers beside the sentence: "10 / 24 / 14 / 8 / 12 / 2". */
export const rulesNumbers = (r: Rules) => FIELDS.map(([k]) => r[k]).join(" / ");

/** "today at 14:00", "tomorrow at 14:00", else the date. */
export function when(ms: number, now = Date.now()): string {
  const d = new Date(ms);
  const time = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  const days = Math.round((new Date(ms).setHours(0, 0, 0, 0) - new Date(now).setHours(0, 0, 0, 0)) / 86_400_000);
  if (days === 0) return `today at ${time}`;
  if (days === 1) return `tomorrow at ${time}`;
  return `${d.toLocaleDateString()} at ${time}`;
}

export interface Impact {
  versions: number;
  profiles: number;
  bytes: number;
  /** some number gets smaller */
  lower: boolean;
}

export const deletes = (i: Impact) => i.lower || i.versions > 0;

export function impactSentence(i: Impact, now = Date.now()): string {
  const from = when(now + 86_400_000, now);
  if (i.versions > 0) return `This deletes ${plural(i.versions, "old version")} of ${plural(i.profiles, "profile")}, ${bytes(i.bytes)}, not before ${from}.`;
  if (i.lower) return `Nothing stored today is deleted. Later versions are deleted sooner, not before ${from}.`;
  return "This deletes nothing.";
}

/** What the server named when it refused (extra of 409 would_delete). `versions` null: too many accounts to count. */
export function deletionWords(extra: Record<string, unknown>, now = Date.now()): string {
  const from = when(now + 86_400_000, now);
  const n = typeof extra.accounts === "number" ? extra.accounts : 0;
  const of = n > 0 ? ` of ${plural(n, "account")}` : "";
  if (extra.versions === 0) return `Nothing stored today is deleted. Later versions${of} are deleted sooner, not before ${from}.`;
  if (typeof extra.versions !== "number") return `This can delete old versions${of} (too many to count), not before ${from}.`;
  return `This deletes ${plural(extra.versions, "old version")}${of}, not before ${from}.`;
}

export const sourceWords = (source: Source, group: string | null | undefined): string =>
  source === "profile_group" || source === "group" ? `Group: ${group ?? "?"}` : source === "own" ? "Own settings" : "Default settings";
