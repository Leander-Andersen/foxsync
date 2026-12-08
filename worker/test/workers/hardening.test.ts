import { env } from "cloudflare:workers";
import { describe, expect, it } from "vitest";
import { gcBlobs } from "../../src/gc";
import { baseEnv, call, enrollDevice, jsonOf, putBlob } from "./helpers";

const e = () => baseEnv();
const DAY = 86_400_000;
const r2key = (id: string) => `blobs/${id.slice(0, 2)}/${id}`;

async function ageBlob(id: string, now: number) {
  await env.DB.prepare("UPDATE blobs SET created_at = ?1, last_seen_at = ?1 WHERE id = ?2").bind(now - 3 * DAY, id).run();
}

describe("WS-11: GC versus blob reuse", () => {
  it("a blob the GC just removed from D1 is reported missing, not present (check and commit cannot reference it)", async () => {
    const d = await enrollDevice();
    const id = await putBlob(d);
    const now = Date.now();
    await ageBlob(id, now);
    let seen: string[] | null = null;
    await gcBlobs(
      e(),
      now,
      {
        afterD1Delete: async () => {
          // the interleaving: a device asks while the GC is between its D1 delete and its R2 delete
          seen = (await jsonOf(await call("/api/blobs/check", { method: "POST", token: d.access, json: { ids: [id] } }))).missing;
        },
      },
    );
    expect(seen).toEqual([id]); // before the fix the ownership row was still there and this was []
    expect(await env.BLOBS.head(r2key(id))).toBeNull();
  });

  it("a re-upload that lands between the GC's D1 delete and its R2 delete keeps the object", async () => {
    const d = await enrollDevice();
    const bytes = crypto.getRandomValues(new Uint8Array(64));
    const id = await putBlob(d, bytes);
    const now = Date.now();
    await ageBlob(id, now);
    await gcBlobs(e(), now, {
      afterD1Delete: async () => {
        const r = await call(`/api/blobs/${id}`, { method: "PUT", token: d.access, body: bytes });
        expect(r.status).toBe(200); // the object still exists in R2, so this is the "existed" path
      },
    });
    expect(await env.BLOBS.head(r2key(id))).not.toBeNull();
    const owned = await env.DB.prepare("SELECT 1 AS x FROM blob_owners WHERE blob_id = ?1").bind(id).first();
    expect(owned).not.toBeNull();
    const row = await env.DB.prepare("SELECT 1 AS x FROM blobs WHERE id = ?1").bind(id).first();
    expect(row).not.toBeNull();
  });

  it("an upload that finds the object already deleted writes it back", async () => {
    const d = await enrollDevice();
    const bytes = crypto.getRandomValues(new Uint8Array(64));
    const id = await putBlob(d, bytes);
    await env.DB.prepare("DELETE FROM blobs WHERE id = ?1").bind(id).run();
    await env.DB.prepare("DELETE FROM blob_owners WHERE blob_id = ?1").bind(id).run();
    // the object is still there: a re-upload registers it again
    expect((await call(`/api/blobs/${id}`, { method: "PUT", token: d.access, body: bytes })).status).toBe(200);
    expect(await env.BLOBS.head(r2key(id))).not.toBeNull();
  });
});
