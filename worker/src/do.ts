import { DurableObject } from "cloudflare:workers";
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
  | { status: "manifest_missing" };

export type SetHeadResult = { status: "ok"; head: string } | { status: "unknown_snapshot" };

const BLOB_CHUNK = 1000;
const BATCH_STMTS = 40;

/**
 * One instance per logical profile. Holds the authoritative head of each layer in its
 * SQLite storage and serialises commits (D1 calls open the input gate, so an explicit
 * in-instance mutex is used rather than relying on gate semantics).
 */
export class ProfileDO extends DurableObject<Env> {
  private chain: Promise<unknown> = Promise.resolve();

  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    ctx.storage.sql.exec("CREATE TABLE IF NOT EXISTS heads (layer TEXT PRIMARY KEY, snapshot_id TEXT NOT NULL)");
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

  async head(layer: Layer): Promise<string | null> {
    return this.readHead(layer);
  }

  commit(input: CommitInput): Promise<CommitResult> {
    return this.serial(async () => {
      const head = this.readHead(input.layer);
      if (input.base !== head) return { status: "conflict", head };
      if (!(await this.env.BLOBS.head(blobKey(input.manifestBlob)))) return { status: "manifest_missing" };

      const id = ulid();
      const now = Date.now();
      const db = this.env.DB;

      // Referenced blob ids first (orphans are cleaned by the cron if the final batch fails).
      const ids = [...new Set(input.blobs)];
      const stmts: D1PreparedStatement[] = [];
      for (let i = 0; i < ids.length; i += BLOB_CHUNK) {
        stmts.push(
          db
            .prepare("INSERT OR IGNORE INTO snapshot_blobs (snapshot_id, blob_id) SELECT ?1, value FROM json_each(?2)")
            .bind(id, JSON.stringify(ids.slice(i, i + BLOB_CHUNK))),
        );
      }
      for (let i = 0; i < stmts.length; i += BATCH_STMTS) await db.batch(stmts.slice(i, i + BATCH_STMTS));

      await db.batch([
        db
          .prepare(
            `INSERT INTO snapshots (id, profile_id, layer, parent_id, merge_parent_id, device_id, created_at, size, manifest_blob)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9)`,
          )
          .bind(id, input.profileId, input.layer, head, input.mergeParent, input.deviceId, now, input.size, input.manifestBlob),
        db
          .prepare(
            `INSERT INTO layer_heads (profile_id, layer, snapshot_id, updated_at) VALUES (?1, ?2, ?3, ?4)
             ON CONFLICT (profile_id, layer) DO UPDATE SET snapshot_id = excluded.snapshot_id, updated_at = excluded.updated_at`,
          )
          .bind(input.profileId, input.layer, id, now),
      ]);
      this.writeHead(input.layer, id);
      return { status: "ok", id };
    });
  }

  /** Rollback / admin: point a layer's head at an existing snapshot of that layer. */
  setHead(profileId: string, layer: Layer, snapshotId: string): Promise<SetHeadResult> {
    return this.serial(async () => {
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
      this.writeHead(layer, snapshotId);
      return { status: "ok", head: snapshotId };
    });
  }
}
