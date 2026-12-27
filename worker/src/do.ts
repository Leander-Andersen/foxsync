import { DurableObject } from "cloudflare:workers";
import { DEFAULT_QUOTA_SNAPSHOT_ROWS } from "./quota";
import { blobKey, ulid, type Layer } from "./util";

export interface CommitInput {
  profileId: string;
  layer: Layer;
  deviceId: string;
  base: string | null;
  mergeParent: string | null;
  manifestBlob: string;
  size: number;
  blobs: string[];
}
export type CommitResult =
  | { status: "ok"; id: string }
  | { status: "conflict"; head: string | null }
  | { status: "manifest_missing" }
  // the account of the profile is being deleted (accountDelete.ts)
  | { status: "gone" }
  // the account would exceed DEFAULT_QUOTA_SNAPSHOT_ROWS reference rows (profiles.ts maps this to quotaExceeded)
  | { status: "snapshot_rows_exceeded"; limit: number; used: number };

export type SetHeadResult = { status: "ok"; head: string } | { status: "unknown_snapshot" } | { status: "gone" };

const BLOB_CHUNK = 1000;
const BATCH_STMTS = 40;

/**
 * One instance per logical profile. Holds the authoritative head of each layer in its
 * SQLite storage and serialises commits (D1 calls open the input gate, so an explicit
 * in-instance mutex is used rather than relying on gate semantics).
 *
 * It also keeps the blob set of each layer's head ("cur"), so that a commit can store only the
 * reference delta against the head (DESIGN section 33) without walking the chain in D1.
 */
export class ProfileDO extends DurableObject<Env> {
  private chain: Promise<unknown> = Promise.resolve();

  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    this.createTables();
  }

  private createTables(): void {
    const sql = this.ctx.storage.sql;
    sql.exec("CREATE TABLE IF NOT EXISTS heads (layer TEXT PRIMARY KEY, snapshot_id TEXT NOT NULL)");
    // cur_for says which snapshot the cur rows of a layer belong to; when it is not the head (first commit
    // after the upgrade, rollback) the set is rebuilt from D1.
    sql.exec("CREATE TABLE IF NOT EXISTS cur (layer TEXT NOT NULL, blob_id TEXT NOT NULL, PRIMARY KEY (layer, blob_id)) WITHOUT ROWID");
    sql.exec("CREATE TABLE IF NOT EXISTS cur_for (layer TEXT PRIMARY KEY, snapshot_id TEXT NOT NULL)");
  }

  private serial<T>(fn: () => Promise<T>): Promise<T> {
    const run = this.chain.then(fn);
    this.chain = run.catch(() => undefined);
    return run;
  }

  private readHead(layer: Layer): string | null {
    const rows = this.ctx.storage.sql.exec("SELECT snapshot_id FROM heads WHERE layer = ?", layer).toArray();
    return rows.length ? (rows[0]!.snapshot_id as string) : null;
  }

  private writeHead(layer: Layer, id: string): void {
    this.ctx.storage.sql.exec("INSERT OR REPLACE INTO heads (layer, snapshot_id) VALUES (?, ?)", layer, id);
  }

  /** The layer's head as D1 has it; the DO's own copy is repaired to match. */
  private async syncHead(profileId: string, layer: Layer): Promise<string | null> {
    const mine = this.readHead(layer);
    const d1 = await this.env.DB.prepare("SELECT snapshot_id FROM layer_heads WHERE profile_id = ?1 AND layer = ?2")
      .bind(profileId, layer)
      .first<{ snapshot_id: string }>();
    if (d1 && d1.snapshot_id !== mine) {
      this.writeHead(layer, d1.snapshot_id);
      return d1.snapshot_id;
    }
    return mine;
  }

  async head(layer: Layer): Promise<string | null> {
    return this.readHead(layer);
  }

  /** The full blob set of the layer's head snapshot (DESIGN section 33). */
  private async currentSet(layer: Layer, head: string | null): Promise<Set<string>> {
    const sql = this.ctx.storage.sql;
    if (head === null) return new Set();
    const mark = sql.exec("SELECT snapshot_id FROM cur_for WHERE layer = ?", layer).toArray();
    if (mark.length && mark[0]!.snapshot_id === head) {
      return new Set(sql.exec("SELECT blob_id FROM cur WHERE layer = ?", layer).toArray().map((r) => r.blob_id as string));
    }
    const set = await fullSetOf(this.env.DB, head);
    this.ctx.storage.transactionSync(() => {
      sql.exec("DELETE FROM cur WHERE layer = ?", layer);
      this.writeCur(layer, [...set], []);
      sql.exec("INSERT OR REPLACE INTO cur_for (layer, snapshot_id) VALUES (?, ?)", layer, head);
    });
    return set;
  }

  private writeCur(layer: Layer, births: string[], deaths: string[]): void {
    const sql = this.ctx.storage.sql;
    for (const b of births) sql.exec("INSERT OR IGNORE INTO cur (layer, blob_id) VALUES (?, ?)", layer, b);
    for (const d of deaths) sql.exec("DELETE FROM cur WHERE layer = ? AND blob_id = ?", layer, d);
  }

  commit(input: CommitInput): Promise<CommitResult> {
    return this.serial(async () => {
      if (await this.ctx.storage.get("purged")) return { status: "gone" };
      // D1 is the truth (PF-5): it is written before the DO moves its own head, and readers use it. Read it on EVERY
      // commit, not only on a mismatch: after a crash between the two writes the DO is behind, and a commit on the
      // stale base would otherwise be accepted and fork the newer head away.
      const head = await this.syncHead(input.profileId, input.layer);
      if (input.base !== head) return { status: "conflict", head };
      // removed for good since the request was let in (purge.ts): write nothing for it
      if (!(await this.env.DB.prepare("SELECT 1 AS x FROM profiles WHERE id = ?1").bind(input.profileId).first())) return { status: "conflict", head: null };
      if (!(await this.env.BLOBS.head(blobKey(input.manifestBlob)))) return { status: "manifest_missing" };

      const id = ulid();
      const now = Date.now();
      const db = this.env.DB;

      // Reference delta against the head: births = declared blobs the head's set lacks, deaths = the head's
      // blobs this snapshot no longer declares. Rows grow with changes, not with snapshots x files.
      // The manifest blob needs no reference row: the snapshot row itself keeps it alive (gc.ts).
      const ids = [...new Set(input.blobs)].filter((b) => b !== input.manifestBlob);
      const declared = new Set(ids);
      const cur = await this.currentSet(input.layer, head);
      const births = ids.filter((b) => !cur.has(b));
      const deaths = [...cur].filter((b) => !declared.has(b));
      const nRows = births.length + deaths.length;

      const used = await refRowsUsed(db, input.profileId);
      if (used + nRows > DEFAULT_QUOTA_SNAPSHOT_ROWS) {
        return { status: "snapshot_rows_exceeded", limit: DEFAULT_QUOTA_SNAPSHOT_ROWS, used };
      }

      // Reference rows first (orphans are cleaned by the cron if the final batch fails).
      const stmts: D1PreparedStatement[] = [];
      for (const [list, dead] of [[births, 0], [deaths, 1]] as const) {
        for (let i = 0; i < list.length; i += BLOB_CHUNK) {
          stmts.push(
            db
              .prepare("INSERT OR IGNORE INTO snapshot_blobs (snapshot_id, blob_id, dead) SELECT ?1, value, ?3 FROM json_each(?2)")
              .bind(id, JSON.stringify(list.slice(i, i + BLOB_CHUNK)), dead),
          );
        }
      }
      for (let i = 0; i < stmts.length; i += BATCH_STMTS) await db.batch(stmts.slice(i, i + BATCH_STMTS));

      await db.batch([
        db
          .prepare(
            `INSERT INTO snapshots (id, profile_id, layer, parent_id, merge_parent_id, device_id, created_at, size, manifest_blob, ref_parent, ref_base)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?4, 0)`,
          )
          .bind(id, input.profileId, input.layer, head, input.mergeParent, input.deviceId, now, input.size, input.manifestBlob),
        db
          .prepare(
            `INSERT INTO layer_heads (profile_id, layer, snapshot_id, updated_at) VALUES (?1, ?2, ?3, ?4)
             ON CONFLICT (profile_id, layer) DO UPDATE SET snapshot_id = excluded.snapshot_id, updated_at = excluded.updated_at`,
          )
          .bind(input.profileId, input.layer, id, now),
        db
          .prepare(
            `INSERT INTO profile_refs (profile_id, n_rows) VALUES (?1, ?2)
             ON CONFLICT (profile_id) DO UPDATE SET n_rows = n_rows + excluded.n_rows`,
          )
          .bind(input.profileId, nRows),
      ]);
      this.ctx.storage.transactionSync(() => {
        this.writeCur(input.layer, births, deaths);
        this.ctx.storage.sql.exec("INSERT OR REPLACE INTO cur_for (layer, snapshot_id) VALUES (?, ?)", input.layer, id);
        this.writeHead(input.layer, id);
      });
      return { status: "ok", id };
    });
  }

  /** The profile was removed for good (purge.ts): forget its heads and blob ids, after any commit under way. */
  forget(): Promise<void> {
    return this.serial(async () => {
      for (const t of ["heads", "cur", "cur_for"]) this.ctx.storage.sql.exec(`DELETE FROM ${t}`);
    });
  }

  /**
   * The account is being deleted (accountDelete.ts): after any commit under way, drop everything and refuse from then
   * on, so that nothing that was on its way writes rows again.
   */
  purge(): Promise<void> {
    return this.serial(async () => {
      await this.ctx.storage.deleteAll();
      this.createTables();
      await this.ctx.storage.put("purged", 1);
    });
  }

  /** Rollback / admin: point a layer's head at an existing snapshot of that layer. */
  setHead(profileId: string, layer: Layer, snapshotId: string): Promise<SetHeadResult> {
    return this.serial(async () => {
      if (await this.ctx.storage.get("purged")) return { status: "gone" };
      await this.syncHead(profileId, layer); // a crashed earlier write is settled before this one
      const snap = await this.env.DB.prepare("SELECT 1 AS ok FROM snapshots WHERE id = ?1 AND profile_id = ?2 AND layer = ?3")
        .bind(snapshotId, profileId, layer)
        .first();
      if (!snap) return { status: "unknown_snapshot" };
      await this.env.DB
        .prepare(
          `INSERT INTO layer_heads (profile_id, layer, snapshot_id, updated_at) VALUES (?1, ?2, ?3, ?4)
           ON CONFLICT (profile_id, layer) DO UPDATE SET snapshot_id = excluded.snapshot_id, updated_at = excluded.updated_at`,
        )
        .bind(profileId, layer, snapshotId, Date.now())
        .run();
      this.writeHead(layer, snapshotId); // cur_for no longer names the head: the next commit rebuilds the set
      return { status: "ok", head: snapshotId };
    });
  }
}

/**
 * The blob set of a snapshot, derived from its reference events (DESIGN section 33): start at the oldest base or
 * root of its ref chain and apply every snapshot's births and deaths on the way down.
 */
export async function fullSetOf(db: D1Database, snapshotId: string): Promise<Set<string>> {
  const { results } = await db
    .prepare(
      `WITH RECURSIVE chain (id, depth) AS (
         SELECT id, 0 FROM snapshots WHERE id = ?1
         UNION ALL
         SELECT s.ref_parent, c.depth + 1 FROM chain c JOIN snapshots s ON s.id = c.id
          WHERE s.ref_base = 0 AND s.ref_parent IS NOT NULL)
       SELECT sb.blob_id AS blob_id, sb.dead AS dead, c.depth AS depth
         FROM chain c JOIN snapshot_blobs sb ON sb.snapshot_id = c.id
        ORDER BY c.depth DESC`,
    )
    .bind(snapshotId)
    .all<{ blob_id: string; dead: number; depth: number }>();
  const set = new Set<string>();
  // deepest (oldest) first; within one snapshot a blob has at most one event
  for (const r of results) {
    if (r.dead) set.delete(r.blob_id);
    else set.add(r.blob_id);
  }
  return set;
}

/** Reference rows the profile's account holds in total (creates the profile's counter on first use). */
export async function refRowsUsed(db: D1Database, profileId: string): Promise<number> {
  const has = await db.prepare("SELECT 1 AS x FROM profile_refs WHERE profile_id = ?1").bind(profileId).first();
  if (!has) {
    await db
      .prepare(
        `INSERT OR IGNORE INTO profile_refs (profile_id, n_rows)
         SELECT ?1, COUNT(*) FROM snapshot_blobs WHERE snapshot_id IN (SELECT id FROM snapshots WHERE profile_id = ?1)`,
      )
      .bind(profileId)
      .run();
  }
  const row = await db
    .prepare(
      `SELECT COALESCE(SUM(r.n_rows), 0) AS used FROM profile_refs r JOIN profiles p ON p.id = r.profile_id
        WHERE p.account_id = (SELECT account_id FROM profiles WHERE id = ?1)`,
    )
    .bind(profileId)
    .first<{ used: number }>();
  return row?.used ?? 0;
}
