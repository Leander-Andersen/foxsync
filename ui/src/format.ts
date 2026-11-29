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

export function absTime(ms: number | null | undefined): string {
  if (!ms) return "never";
  const d = new Date(ms);
  return d.toISOString().replace("T", " ").slice(0, 19) + " UTC";
}

export function bytes(n: number | null | undefined): string {
  if (n === null || n === undefined) return "-";
  if (n < 1024) return `${n} B`;
  const u = ["KiB", "MiB", "GiB", "TiB"];
  let v = n / 1024;
  let i = 0;
  while (v >= 1024 && i < u.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v >= 100 ? v.toFixed(0) : v.toFixed(1)} ${u[i]}`;
}

export const shortId = (id: string | null | undefined) => (id ? id.slice(-8) : "-");
export const familyName = (f: string) => (f === "firefox" ? "Firefox" : f === "waterfox" ? "Waterfox" : f === "common" ? "Common" : f);
export const plural = (n: number, one: string, many = one + "s") => `${n} ${n === 1 ? one : many}`;

/** Short, human comparable fingerprint of an age public key. */
export function fingerprint(pubkey: string): string {
  const t = pubkey.replace(/^age1/, "");
  return (t.slice(0, 6) + "…" + t.slice(-6)).toUpperCase();
}
