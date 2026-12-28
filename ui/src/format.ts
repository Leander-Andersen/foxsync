export function relTime(ms: number | null | undefined, now = Date.now()): string {
  if (!ms) return "never";
  const d = now - ms;
  if (d < 0) return "just now";
  const s = Math.floor(d / 1000);
  if (s < 45) return "just now";
  const m = Math.floor(s / 60);
  if (m < 60) return `${Math.max(m, 1)} min ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h} h ago`;
  const dd = Math.floor(h / 24);
  if (dd < 60) return `${dd} day${dd === 1 ? "" : "s"} ago`;
  return new Date(ms).toISOString().slice(0, 10);
}

export function bytes(n: number | null | undefined): string {
  if (n === null || n === undefined) return "-";
  if (n < 1024) return `${n} B`;
  const u = ["KB", "MB", "GB", "TiB"];
  let v = n / 1024;
  let i = 0;
  while (v >= 1024 && i < u.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v >= 100 ? v.toFixed(0) : v.toFixed(1)} ${u[i]}`;
}

export const shortId = (id: string | null | undefined) => (id ? id.slice(-8) : "-");
const FAMILY_NAMES: Record<string, string> = { firefox: "Firefox", waterfox: "Waterfox", chromium: "Chromium", chrome: "Chrome", brave: "Brave", vivaldi: "Vivaldi", edge: "Edge", opera: "Opera", operagx: "Opera GX", common: "Common" };
export const familyName = (f: string) => FAMILY_NAMES[f] ?? f;
export const isChromiumBrowser = (f: string) => f in FAMILY_NAMES && !["firefox", "waterfox", "common"].includes(f);
export const CHROMIUM_NOT_YET = "Not synced yet for Chrome-family browsers: passwords, sign-ins (cookies), open tabs and the data of extensions.";
export const plural = (n: number, one: string, many = one + "s") => `${n} ${n === 1 ? one : many}`;

export { fingerprint } from "./fingerprint";

const pad2 = (n: number) => String(n).padStart(2, "0");
/** Local clock time of an instant: "23:41" today, "3 Dec 23:41" on another day. "never" for nothing. */
export function clock(ms: number | null | undefined, now = Date.now()): string {
  if (!ms) return "never";
  const d = new Date(ms);
  const t = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
  const n = new Date(now);
  if (d.getFullYear() === n.getFullYear() && d.getMonth() === n.getMonth() && d.getDate() === n.getDate()) return t;
  return `${d.getDate()} ${["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"][d.getMonth()]} ${t}`;
}
/** hh:mm:ss in local time (the "Updated" stamps). */
export function clockSec(ms: number | null | undefined): string {
  if (!ms) return "never";
  const d = new Date(ms);
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`;
}

export { ENROLL_CODE_MINUTES } from "./errors";

/** What to do on a computer to get its foxsync page: the thing one can click first, the command after it. */
export const OPEN_APP = "open foxsync (the fox icon near the clock, or the Start or application menu)";

/** A page of the website of the configured server, or null when the address is not an http(s) one. */
export function webAppUrl(server: string | undefined, route: string): string | null {
  try {
    const u = new URL(server ?? "");
    if (u.protocol !== "https:" && u.protocol !== "http:") return null;
    return u.origin + u.pathname.replace(/\/+$/, "") + "/app/#" + route;
  } catch {
    return null;
  }
}

/** A time to come, today or within a day: the clock time. (relTime only speaks of the past.) */
export const clockTime = (ms: number): string => new Date(ms).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });

export { exactTime, localDate, localTime } from "./time.ts";
