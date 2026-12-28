// What Cloudflare charges (design section 121): the list prices, each with where and when it was read. The plan's free
// amounts are deliberately not here: the Costs page counts every unit at its price. An administrator may set another
// price per line. No imports: the node tests read this file.

export const PRICES_DATE = "2026-12-28";

export type Part = "requests" | "database" | "files" | "objects" | "logs" | "mail" | "plan";
export const PART_NAMES: Record<Part, string> = {
  requests: "Requests and CPU",
  database: "Database",
  files: "File storage",
  objects: "Durable Objects",
  logs: "Logs",
  mail: "Mail",
  plan: "Plan fee",
};

/** How a quantity is known: counted or read from the service ("measured"), or worked out from something else. */
export type How = "measured" | "estimated" | "fixed";

export interface Price {
  id: string;
  part: Part;
  name: string;
  /** what the price is for, as people read it */
  unit: string;
  /** how many of the quantity one price buys */
  per: number;
  /** US dollars */
  list: number;
  how: How;
  link: string;
  note?: string;
}

const WORKERS = "https://developers.cloudflare.com/workers/platform/pricing/";
const D1 = "https://developers.cloudflare.com/d1/platform/pricing/";
const R2 = "https://developers.cloudflare.com/r2/pricing/";
const DO = "https://developers.cloudflare.com/durable-objects/platform/pricing/";
const LOGS = "https://developers.cloudflare.com/observability/pricing/";

export const PRICES: Price[] = [
  { id: "plan", part: "plan", name: "Workers Paid plan", unit: "month", per: 1, list: 5, how: "fixed", link: WORKERS },
  { id: "requests", part: "requests", name: "Worker requests", unit: "million requests", per: 1e6, list: 0.3, how: "measured", link: WORKERS },
  { id: "cpu", part: "requests", name: "Worker CPU time", unit: "million ms", per: 1e6, list: 0.02, how: "estimated", link: WORKERS, note: "A Worker cannot read its own CPU time: requests times the milliseconds per request set below." },
  { id: "d1_read", part: "database", name: "D1 rows read", unit: "million rows", per: 1e6, list: 0.001, how: "measured", link: D1 },
  { id: "d1_written", part: "database", name: "D1 rows written", unit: "million rows", per: 1e6, list: 1, how: "measured", link: D1 },
  { id: "d1_storage", part: "database", name: "D1 storage", unit: "GB-month", per: 1, list: 0.75, how: "estimated", link: D1, note: "The size of the database is measured; an account's share of it is estimated from how many rows it has." },
  { id: "d1_databases", part: "database", name: "D1 databases", unit: "database-month", per: 1, list: 0.1, how: "fixed", link: WORKERS },
  { id: "r2_a", part: "files", name: "R2 class A operations (write, list)", unit: "million operations", per: 1e6, list: 4.5, how: "measured", link: R2 },
  { id: "r2_b", part: "files", name: "R2 class B operations (read)", unit: "million operations", per: 1e6, list: 0.36, how: "measured", link: R2 },
  { id: "r2_storage", part: "files", name: "R2 storage", unit: "GB-month", per: 1, list: 0.0185, how: "measured", link: R2, note: "The price from 2027. Subscriptions from before keep $0.015 until 15 March 2027." },
  { id: "do_requests", part: "objects", name: "Durable Object requests", unit: "million requests", per: 1e6, list: 0.15, how: "measured", link: DO },
  { id: "do_duration", part: "objects", name: "Durable Object duration", unit: "million GB-s", per: 1e6, list: 12.5, how: "estimated", link: DO, note: "128 MB for the time each call took." },
  { id: "do_read", part: "objects", name: "Durable Object rows read", unit: "million rows", per: 1e6, list: 0.001, how: "measured", link: DO },
  { id: "do_written", part: "objects", name: "Durable Object rows written", unit: "million rows", per: 1e6, list: 1, how: "measured", link: DO },
  { id: "do_storage", part: "objects", name: "Durable Object storage", unit: "GB-month", per: 1, list: 0.2, how: "measured", link: DO, note: "As it was at each profile's last upload." },
  { id: "log_ingest", part: "logs", name: "Logs and traces taken in", unit: "GB", per: 1, list: 0.25, how: "estimated", link: LOGS, note: "Entries times the bytes per entry set below." },
  { id: "log_storage", part: "logs", name: "Logs and traces kept", unit: "GB-month", per: 1, list: 0.1, how: "estimated", link: LOGS, note: "Kept 7 days." },
  { id: "mail", part: "mail", name: "Mail", unit: "thousand mails", per: 1000, list: 0, how: "measured", link: "", note: "Not Cloudflare's: set what your mail service charges." },
];

export const ASSUMPTIONS = [
  { id: "cpu_ms_per_request", name: "CPU milliseconds per request", value: 5, max: 30_000 },
  { id: "log_bytes_per_event", name: "Bytes per log or trace entry", value: 1500, max: 1_000_000 },
] as const;

export interface Settings {
  prices: Record<string, number>;
  assumptions: Record<string, number>;
  currency: { code: string; rate: number } | null;
}
export const NO_SETTINGS: Settings = { prices: {}, assumptions: {}, currency: null };

export const priceOf = (p: Price, s: Settings): number => s.prices[p.id] ?? p.list;
export const assumed = (id: (typeof ASSUMPTIONS)[number]["id"], s: Settings): number => s.assumptions[id] ?? ASSUMPTIONS.find((a) => a.id === id)!.value;

export interface Line {
  id: string;
  qty: number;
  usd: number;
}

/** Quantities by price id, each in the unit the count is in, priced. A quantity of nothing gives no line. */
export function priced(quantities: Record<string, number>, s: Settings): Line[] {
  const lines: Line[] = [];
  for (const p of PRICES) {
    const qty = quantities[p.id] ?? 0;
    if (qty > 0) lines.push({ id: p.id, qty, usd: (qty / p.per) * priceOf(p, s) });
  }
  return lines;
}

export const total = (lines: Line[]): number => lines.reduce((n, l) => n + l.usd, 0);

export function byPart(lines: Line[]): Partial<Record<Part, number>> {
  const out: Partial<Record<Part, number>> = {};
  for (const l of lines) {
    const part = PRICES.find((p) => p.id === l.id)!.part;
    out[part] = (out[part] ?? 0) + l.usd;
  }
  return out;
}
