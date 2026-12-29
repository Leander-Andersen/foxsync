// Counting what each account uses (design section 121). Every request gets its own count, the bindings are wrapped so that
// what they do is noted, and the counts are collected in memory and written now and then: one row per account and day.
// An instance that goes away before it has written loses what it had collected.

/** The columns of usage_counters that are summed. */
export const COUNTED = ["requests", "d1_read", "d1_written", "r2_a", "r2_b", "do_requests", "do_ms", "do_read", "do_written", "mails", "log_events", "meter_rows"] as const;
/** The columns that are a size at a moment: the largest seen that day stays. */
export const GAUGES = ["d1_bytes", "diag_bytes", "r2_shared_bytes"] as const;
export type Column = (typeof COUNTED)[number] | (typeof GAUGES)[number];
export type Counts = Record<Column, number>;

export interface Tally extends Counts {
  /** '' is work that belongs to nobody (cron, clean-up, sign-in, downloads, administration) */
  account: string;
  /** calls to the database, the file storage and the Durable Objects: each is a span in the traces */
  calls: number;
}

export function emptyCounts(): Counts {
  return Object.fromEntries([...COUNTED, ...GAUGES].map((c) => [c, 0])) as Counts;
}
export function newTally(): Tally {
  return { ...emptyCounts(), account: "", calls: 0 };
}

function add(into: Counts, from: Partial<Counts>): void {
  for (const c of COUNTED) into[c] += from[c] ?? 0;
  for (const c of GAUGES) into[c] = Math.max(into[c], from[c] ?? 0);
}

/** What another part of the server counted for the same request (the Durable Object of a profile). */
export function addUsage(t: Tally, u: Partial<Tally> | undefined): void {
  if (!u) return;
  add(t, u);
  t.calls += u.calls ?? 0;
}

const RAW = Symbol("raw");
const TALLY = Symbol("tally");

/** The binding behind a wrapped one (something that remembers a database must remember the real one). */
export const raw = <T>(x: T): T => ((x as { [RAW]?: T })[RAW] ?? x) as T;

function noteMeta(t: Tally, gauge: "d1_bytes" | "diag_bytes", meta: { rows_read?: number; rows_written?: number; size_after?: number } | undefined): void {
  if (!meta) return;
  t.d1_read += meta.rows_read ?? 0;
  t.d1_written += meta.rows_written ?? 0;
  t[gauge] = Math.max(t[gauge], meta.size_after ?? 0);
}

function meterD1(db: D1Database, t: Tally, gauge: "d1_bytes" | "diag_bytes"): D1Database {
  const noted = <R extends D1Result<unknown>>(r: R): R => {
    noteMeta(t, gauge, r.meta);
    return r;
  };
  const statement = (s: D1PreparedStatement): D1PreparedStatement => {
    const wrapped = {
      [RAW]: s,
      bind: (...a: unknown[]) => statement(s.bind(...a)),
      all: async () => (t.calls++, noted(await s.all())),
      run: async () => (t.calls++, noted(await s.run())),
      // first() does not say what it cost, so it is all() and the first row
      first: async (column?: string) => {
        t.calls++;
        const row = noted(await s.all<Record<string, unknown>>()).results[0];
        if (row === undefined) return null;
        if (column === undefined) return row;
        if (!(column in row)) throw new Error("D1_COLUMN_NOTFOUND: " + column);
        return row[column];
      },
      // no figures come with raw(): the call is counted, its rows are not
      raw: (...a: []) => (t.calls++, s.raw(...a)),
    };
    return wrapped as unknown as D1PreparedStatement;
  };
  return {
    [RAW]: db,
    prepare: (q: string) => statement(db.prepare(q)),
    batch: async (stmts: D1PreparedStatement[]) => {
      t.calls++;
      return (await db.batch(stmts.map(raw))).map(noted);
    },
    exec: (q: string) => (t.calls++, db.exec(q)),
    dump: () => db.dump(),
  } as unknown as D1Database;
}

function meterR2(b: R2Bucket, t: Tally): R2Bucket {
  const a = () => (t.calls++, t.r2_a++);
  const bee = () => (t.calls++, t.r2_b++);
  return {
    [RAW]: b,
    get: (...x: Parameters<R2Bucket["get"]>) => (bee(), b.get(...x)),
    head: (key: string) => (bee(), b.head(key)),
    put: (...x: Parameters<R2Bucket["put"]>) => (a(), b.put(...x)),
    list: (o?: R2ListOptions) => (a(), b.list(o)),
    delete: (k: string | string[]) => (t.calls++, b.delete(k)), // costs nothing
    createMultipartUpload: (...x: Parameters<R2Bucket["createMultipartUpload"]>) => (a(), b.createMultipartUpload(...x)),
    resumeMultipartUpload: (...x: Parameters<R2Bucket["resumeMultipartUpload"]>) => b.resumeMultipartUpload(...x),
  } as unknown as R2Bucket;
}

/** The same environment with its bindings counting into `t`. Everything else is the environment itself. */
export function metered(env: Env, t: Tally): Env {
  const own: Record<string | symbol, unknown> = { [TALLY]: t };
  if (env.DB) own.DB = meterD1(env.DB, t, "d1_bytes");
  if (env.DIAG_DB) own.DIAG_DB = meterD1(env.DIAG_DB, t, "diag_bytes");
  if (env.BLOBS) own.BLOBS = meterR2(env.BLOBS, t);
  return new Proxy(env, { get: (target, k) => (k in own ? own[k] : Reflect.get(target, k)) });
}

/** The count of the request this environment belongs to; undefined outside one. */
export const tallyOf = (env: Env): Tally | undefined => (env as unknown as { [TALLY]?: Tally })[TALLY];

// ---- collecting and writing ----

export const utcDay = (now: number): number => Math.floor(now / 86_400_000);

let pending = new Map<string, Counts>();
let scheduledAt = 0;
let writtenAt = 0;
/** How long counts are collected before they are written, while the instance has time for it (METER_DELAY_MS; 0: no timer). */
export const FLUSH_DELAY_MS = 25_000;
/** With many accounts waiting, writes come further apart: on average no more than one row in this long. */
export const MS_PER_ROW = 5_000;

function put(day: number, account: string, c: Partial<Counts>): void {
  const key = `${day}|${account}`;
  let row = pending.get(key);
  if (!row) pending.set(key, (row = emptyCounts()));
  add(row, c);
}

/**
 * A request (or a cron run) is over: its count joins the others in memory. With `ctx`, one write is set for a little
 * later; the requests that come until then ride on it.
 */
export function record(env: Env, t: Tally, ctx?: ExecutionContext, now = Date.now()): void {
  if (env.REQUEST_LOGS !== "off") t.log_events += 1 + t.calls;
  put(utcDay(now), t.account, t);
  const delay = Number(env.METER_DELAY_MS ?? FLUSH_DELAY_MS);
  // a write that was set and never ran (the instance was stopped in between) does not block the next one
  if (ctx && delay > 0 && now - scheduledAt > delay + 30_000 && now - writtenAt >= pending.size * MS_PER_ROW - delay) {
    scheduledAt = now;
    ctx.waitUntil(
      new Promise((done) => setTimeout(done, delay)).then(() => {
        scheduledAt = 0;
        return flushUsage(env);
      }),
    );
  }
}

const COLUMNS = [...COUNTED, ...GAUGES];
const UPSERT = `INSERT INTO usage_counters (tenant, account_id, day, ${COLUMNS.join(", ")})
  SELECT '', ?1, ?2, ${COLUMNS.map((_, i) => "?" + (i + 3)).join(", ")}
   WHERE ?1 = '' OR EXISTS (SELECT 1 FROM accounts WHERE id = ?1 AND deleting_at IS NULL)
  ON CONFLICT (tenant, account_id, day) DO UPDATE SET
   ${[...COUNTED.map((c) => `${c} = ${c} + excluded.${c}`), ...GAUGES.map((c) => `${c} = MAX(${c}, excluded.${c})`)].join(", ")}`;

/**
 * Writes what has been collected, one row per account and day in one batch. What the write itself costs is counted as
 * shared work and goes out with the next one. Never throws: counting must not break anything.
 */
export async function flushUsage(env: Env, now = Date.now()): Promise<void> {
  if (!pending.size) return;
  writtenAt = now;
  const rows = pending;
  pending = new Map();
  const db = raw(env.DB);
  try {
    const res = await db.batch(
      [...rows].map(([key, c]) => {
        const at = key.indexOf("|");
        return db.prepare(UPSERT).bind(key.slice(at + 1), Number(key.slice(0, at)), ...COLUMNS.map((col) => Math.round(c[col])));
      }),
    );
    const cost = newTally();
    for (const r of res) noteMeta(cost, "d1_bytes", r.meta);
    cost.meter_rows = cost.d1_written;
    put(utcDay(now), "", cost);
  } catch (e) {
    console.error("usage write failed", e instanceof Error ? e.name : typeof e);
    for (const [key, c] of rows) put(Number(key.split("|")[0]), key.slice(key.indexOf("|") + 1), c); // next time
  }
}

/** Tests only. */
export function resetMeter(): void {
  pending = new Map();
  scheduledAt = 0;
  writtenAt = 0;
}
