// One way to write a moment (0.13): local time everywhere, the zone where it is spelled out. No imports, so that
// tests/unit.mjs can read it.
const pad2 = (n: number) => String(n).padStart(2, "0");
const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
const hhmm = (d: Date) => `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;

/** "27 Dec 2026" in local time. */
export function localDate(ms: number): string {
  const d = new Date(ms);
  return `${d.getDate()} ${MONTHS[d.getMonth()]} ${d.getFullYear()}`;
}

/** "today at 14:26", "tomorrow at 14:28", "yesterday at 09:00", else "27 Dec 2026, 14:26". "never" for nothing. */
export function localTime(ms: number | null | undefined, now = Date.now()): string {
  if (!ms) return "never";
  const day = (t: number) => new Date(t).setHours(0, 0, 0, 0);
  // rounded: a day with a clock change is 23 or 25 hours
  const days = Math.round((day(ms) - day(now)) / 86_400_000);
  const near = days === 0 ? "today" : days === 1 ? "tomorrow" : days === -1 ? "yesterday" : "";
  const d = new Date(ms);
  return near ? `${near} at ${hhmm(d)}` : `${localDate(ms)}, ${hhmm(d)}`;
}

/** The exact moment with its zone, for the tooltip and for screen readers: "27 Dec 2026, 14:26:05 UTC+01:00". */
export function exactTime(ms: number | null | undefined): string {
  if (!ms) return "never";
  const d = new Date(ms);
  const off = -d.getTimezoneOffset();
  const zone = `UTC${off < 0 ? "-" : "+"}${pad2(Math.floor(Math.abs(off) / 60))}:${pad2(Math.abs(off) % 60)}`;
  return `${localDate(ms)}, ${hhmm(d)}:${pad2(d.getSeconds())} ${zone}`;
}
