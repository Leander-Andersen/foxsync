// What the server costs, per account and shared (design section 121): the counts of meter.ts, the stored sizes, and the
// prices of prices.ts. Everything is worked out here, so that the website and `foxsync admin costs` show the same.
import { asAdmin } from "./admins";
import { flushUsage, COUNTED, utcDay, type Counts } from "./meter";
import { ASSUMPTIONS, NO_SETTINGS, PART_NAMES, PRICES, PRICES_DATE, assumed, byPart, priced, total, type Line, type Settings } from "./prices";
import { auditStmt, bad, HttpError, json, parseUlid, readJson } from "./util";

const DAY_MS = 86_400_000;
const GB = 1e9;
/** Daily counts are kept this long (13 months). */
export const KEEP_DAYS = 396;

export async function loadSettings(env: Env): Promise<Settings> {
  const row = await env.DB.prepare("SELECT value FROM server_settings WHERE key = 'costs'").first<{ value: string }>();
  try {
    return { ...NO_SETTINGS, ...(row ? (JSON.parse(row.value) as Partial<Settings>) : {}) };
  } catch {
    return NO_SETTINGS;
  }
}

/** PUT: {prices: {id: number | null}, assumptions: {id: number | null}, currency: {code, rate} | null}. null: the list price. */
export async function putPrices(req: Request, env: Env, email: string): Promise<Response> {
  const body = await readJson(req);
  const now = await loadSettings(env);
  const merge = (have: Record<string, number>, given: unknown, known: readonly { id: string }[], max: (id: string) => number) => {
    const out = { ...have };
    if (given === undefined) return out;
    if (typeof given !== "object" || given === null || Array.isArray(given)) bad("invalid_prices");
    for (const [id, v] of Object.entries(given as Record<string, unknown>)) {
      if (!known.some((k) => k.id === id)) bad("invalid_prices");
      if (v === null) delete out[id];
      else if (typeof v !== "number" || !Number.isFinite(v) || v < 0 || v > max(id)) bad("invalid_prices");
      else out[id] = v as number;
    }
    return out;
  };
  const next: Settings = {
    prices: merge(now.prices, body.prices, PRICES, () => 1e6),
    assumptions: merge(now.assumptions, body.assumptions, ASSUMPTIONS, (id) => ASSUMPTIONS.find((a) => a.id === id)!.max),
    currency: now.currency,
  };
  if (body.currency !== undefined) {
    const c = body.currency as { code?: unknown; rate?: unknown } | null;
    if (c === null) next.currency = null;
    else {
      if (typeof c !== "object" || typeof c.code !== "string" || !/^[A-Z]{3}$/.test(c.code) || c.code === "USD") bad("invalid_currency");
      const rate = (c as { rate?: unknown }).rate;
      if (typeof rate !== "number" || !Number.isFinite(rate) || rate <= 0 || rate > 1e6) bad("invalid_currency");
      next.currency = { code: (c as { code: string }).code, rate: rate as number };
    }
  }
  const at = Date.now();
  await asAdmin(env, { email }, [
    env.DB.prepare("INSERT INTO server_settings (key, value, updated_at, updated_by) VALUES ('costs', ?1, ?2, ?3) ON CONFLICT(key) DO UPDATE SET value = ?1, updated_at = ?2, updated_by = ?3").bind(JSON.stringify(next), at, email),
    auditStmt(env, email, "costs.prices", null),
  ]);
  return overview(env);
}

export const PERIODS = ["month", "last30", "projected"] as const;
export type Period = (typeof PERIODS)[number];

interface Span {
  /** the days whose counts belong to the period */
  from: number;
  /** counts are multiplied by this (only the forecast does) */
  scale: number;
  /** stored bytes times this is GB-months */
  months: number;
}

function spans(now: number, since: number): Record<Period, Span> {
  const d = new Date(now);
  const start = Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), 1);
  const days = new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + 1, 0)).getUTCDate();
  const elapsed = (now - start) / DAY_MS;
  // counting may have started inside the month: the forecast goes by the days that were counted (an hour at least)
  const counted = Math.max((now - Math.max(start, since)) / DAY_MS, 1 / 24);
  return {
    month: { from: utcDay(start), scale: 1, months: elapsed / days },
    last30: { from: utcDay(now) - 29, scale: 1, months: 1 },
    projected: { from: utcDay(start), scale: days / counted, months: 1 },
  };
}

interface Row extends Counts {
  account_id: string;
  day: number;
}

interface Data {
  now: number;
  since: number;
  settings: Settings;
  accounts: { id: string; name: string }[];
  span: Record<Period, Span>;
  /** '' is the shared work */
  quantities: (id: string, period: Period) => Record<string, number>;
}

async function load(env: Env, now: number): Promise<Data> {
  await flushUsage(env, now); // what this instance holds
  const d = new Date(now);
  const from = Math.min(utcDay(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), 1)), utcDay(now) - 29);
  const [rSince, rAccounts, rRows, rStored, rWeights, rObjects, rGauges] = await env.DB.batch([
    env.DB.prepare("SELECT value FROM server_settings WHERE key = 'usage_since'"),
    env.DB.prepare("SELECT id, name, used_bytes FROM accounts WHERE deleting_at IS NULL ORDER BY name LIMIT 5000"),
    env.DB.prepare("SELECT * FROM usage_counters WHERE day >= ?1").bind(from),
    env.DB.prepare("SELECT account_id, day, used_bytes FROM usage_daily WHERE day >= ?1").bind(from),
    env.DB.prepare(
      `SELECT p.account_id AS id, COALESCE(SUM(r.n_rows), 0) + COALESCE(SUM((SELECT COUNT(*) FROM snapshots s WHERE s.profile_id = p.id)), 0) AS n
         FROM profiles p LEFT JOIN profile_refs r ON r.profile_id = p.id GROUP BY p.account_id`,
    ),
    env.DB.prepare(
      `SELECT p.account_id AS id, SUM(h.b) AS n FROM (SELECT profile_id, MAX(do_bytes) AS b FROM layer_heads GROUP BY profile_id) h
         JOIN profiles p ON p.id = h.profile_id GROUP BY p.account_id`,
    ),
    env.DB.prepare(
      `SELECT (SELECT d1_bytes FROM usage_counters WHERE d1_bytes > 0 ORDER BY day DESC LIMIT 1) AS d1,
              (SELECT diag_bytes FROM usage_counters WHERE diag_bytes > 0 ORDER BY day DESC LIMIT 1) AS diag,
              (SELECT r2_shared_bytes FROM usage_counters WHERE r2_shared_bytes > 0 ORDER BY day DESC LIMIT 1) AS releases`,
    ),
  ]);
  const settings = await loadSettings(env);
  const since = Number((rSince!.results[0] as { value?: string } | undefined)?.value ?? now);
  const accounts = rAccounts!.results as { id: string; name: string; used_bytes: number }[];
  const rows = rRows!.results as unknown as Row[];
  const stored = rStored!.results as { account_id: string; day: number; used_bytes: number }[];
  const weights = new Map((rWeights!.results as { id: string; n: number }[]).map((w) => [w.id, w.n]));
  const objects = new Map((rObjects!.results as { id: string; n: number | null }[]).map((w) => [w.id, w.n ?? 0]));
  const gauges = (rGauges!.results[0] ?? {}) as { d1: number | null; diag: number | null; releases: number | null };
  const span = spans(now, since);
  const weightSum = accounts.reduce((n, a) => n + 1 + (weights.get(a.id) ?? 0), 0);
  const databases = env.DIAG_DB ? 2 : 1;

  const sums = new Map<string, Counts>();
  for (const period of PERIODS)
    for (const r of rows) {
      if (r.day < span[period].from) continue;
      const key = period + "|" + r.account_id;
      let s = sums.get(key);
      if (!s) sums.set(key, (s = Object.fromEntries(COUNTED.map((c) => [c, 0])) as Counts));
      for (const c of COUNTED) s[c] += r[c];
    }

  const quantities = (id: string, period: Period): Record<string, number> => {
    const { from: first, scale, months } = span[period];
    const s = sums.get(period + "|" + id);
    const n = (c: (typeof COUNTED)[number]) => (s?.[c] ?? 0) * scale;
    const acc = id === "" ? null : accounts.find((a) => a.id === id)!;
    let r2Bytes = gauges.releases ?? 0;
    let dbBytes = 0;
    if (acc) {
      const daily = stored.filter((x) => x.account_id === id && x.day >= first);
      r2Bytes = daily.length ? daily.reduce((t, x) => t + x.used_bytes, 0) / daily.length : acc.used_bytes;
      dbBytes = accounts.length ? ((gauges.d1 ?? 0) + (gauges.diag ?? 0)) * ((1 + (weights.get(id) ?? 0)) / weightSum) : 0;
    } else if (!accounts.length) dbBytes = (gauges.d1 ?? 0) + (gauges.diag ?? 0);
    const logGB = (n("log_events") * assumed("log_bytes_per_event", settings)) / GB;
    return {
      ...(acc ? {} : { plan: 1, d1_databases: databases }),
      requests: n("requests"),
      cpu: n("requests") * assumed("cpu_ms_per_request", settings),
      d1_read: n("d1_read"),
      d1_written: n("d1_written"),
      d1_storage: (dbBytes / GB) * months,
      r2_a: n("r2_a"),
      r2_b: n("r2_b"),
      r2_storage: (r2Bytes / GB) * months,
      do_requests: n("do_requests"),
      do_duration: (n("do_ms") / 1000) * 0.128,
      do_read: n("do_read"),
      do_written: n("do_written"),
      do_storage: ((acc ? (objects.get(id) ?? 0) : 0) / GB) * months,
      log_ingest: logGB,
      log_storage: (logGB * 7) / 30,
      mail: n("mails"),
    };
  };
  return { now, since, settings, accounts, span, quantities };
}

const brief = (lines: Line[]) => ({ total: total(lines), parts: byPart(lines) });
const mean = (xs: number[]) => (xs.length ? xs.reduce((a, b) => a + b, 0) / xs.length : 0);

/** The priced catalogue and where counting stands: what every answer carries. */
function about(env: Env, data: Data) {
  return {
    now: data.now,
    since: data.since,
    // one server is one tenant today; the counts have a column for more
    tenant: "this server",
    currency: data.settings.currency,
    list_date: PRICES_DATE,
    part_names: PART_NAMES,
    prices: PRICES.map((p) => ({ ...p, price: data.settings.prices[p.id] ?? p.list, changed: data.settings.prices[p.id] !== undefined })),
    assumptions: ASSUMPTIONS.map((a) => ({ id: a.id, name: a.name, default: a.value, value: assumed(a.id, data.settings), changed: data.settings.assumptions[a.id] !== undefined })),
    logs: env.REQUEST_LOGS !== "off",
  };
}

export async function overview(env: Env, now = Date.now()): Promise<Response> {
  const data = await load(env, now);
  const accounts = data.accounts.map((a) => ({
    id: a.id,
    name: a.name,
    ...(Object.fromEntries(PERIODS.map((p) => [p, brief(priced(data.quantities(a.id, p), data.settings))])) as Record<Period, ReturnType<typeof brief>>),
  }));
  const periods = Object.fromEntries(
    PERIODS.map((p) => {
      const shared = brief(priced(data.quantities("", p), data.settings));
      const each = accounts.map((a) => a[p].total).sort((x, y) => y - x);
      const own = each.reduce((x, y) => x + y, 0);
      return [p, { total: own + shared.total, shared, average: mean(each), heaviest_tenth: mean(each.slice(0, Math.ceil(each.length / 10))) }];
    }),
  ) as Record<Period, { total: number; shared: ReturnType<typeof brief>; average: number; heaviest_tenth: number }>;
  // what the counting itself wrote, in the last 30 days
  const rows = data.quantities("", "last30").d1_written;
  const meter = await env.DB.prepare("SELECT COALESCE(SUM(meter_rows), 0) AS n FROM usage_counters WHERE day >= ?1").bind(data.span.last30.from).first<{ n: number }>();
  accounts.sort((a, b) => b.last30.total - a.last30.total || a.name.localeCompare(b.name));
  return json({ ...about(env, data), periods, accounts, counting: { rows: meter?.n ?? 0, of_rows: rows } });
}

/** One account line by line; "shared" for the work that belongs to nobody. */
export async function detail(env: Env, rawId: string, now = Date.now()): Promise<Response> {
  const data = await load(env, now);
  let id = "";
  let name = "Shared";
  if (rawId !== "shared") {
    id = parseUlid(rawId);
    const acc = data.accounts.find((a) => a.id === id);
    if (!acc) throw new HttpError(404, "account_not_found");
    name = acc.name;
  }
  const periods = Object.fromEntries(
    PERIODS.map((p) => {
      const lines = priced(data.quantities(id, p), data.settings);
      return [p, { ...brief(lines), lines }];
    }),
  );
  return json({ ...about(env, data), account: { id: id || "shared", name }, periods });
}

/** For the nightly run: the size of the release files (nobody's), and counts older than they are kept. */
export async function usageNightly(env: Env, now: number): Promise<void> {
  let bytes = 0;
  let cursor: string | undefined;
  do {
    const page: R2Objects = await env.BLOBS.list({ prefix: "agent/", cursor });
    for (const o of page.objects) bytes += o.size;
    cursor = page.truncated ? page.cursor : undefined;
  } while (cursor);
  await env.DB.batch([
    env.DB.prepare(
      `INSERT INTO usage_counters (tenant, account_id, day, r2_shared_bytes) VALUES ('', '', ?1, ?2)
       ON CONFLICT (tenant, account_id, day) DO UPDATE SET r2_shared_bytes = excluded.r2_shared_bytes`,
    ).bind(utcDay(now), bytes),
    env.DB.prepare("DELETE FROM usage_counters WHERE day < ?1").bind(utcDay(now) - KEEP_DAYS),
  ]);
}

/** When accounts are merged, what the source used is the target's. */
export function moveUsageStmts(env: Env, target: string, source: string): D1PreparedStatement[] {
  return [
    env.DB.prepare(
      `INSERT INTO usage_counters (tenant, account_id, day, ${COUNTED.join(", ")})
       SELECT tenant, ?1, day, ${COUNTED.join(", ")} FROM usage_counters WHERE account_id = ?2
       ON CONFLICT (tenant, account_id, day) DO UPDATE SET ${COUNTED.map((c) => `${c} = ${c} + excluded.${c}`).join(", ")}`,
    ).bind(target, source),
    env.DB.prepare("DELETE FROM usage_counters WHERE account_id = ?1").bind(source),
  ];
}
