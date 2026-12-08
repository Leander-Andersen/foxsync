import { env } from "cloudflare:workers";
import { afterEach, describe, expect, it } from "vitest";
import { OLD_RELEASE_GRACE_MS, pruneOldReleases, setReleasePubkeyForTests } from "../../src/agent";
import { signedRelease } from "./helpers";

afterEach(() => setReleasePubkeyForTests(null));

const keys = async () => (await env.BLOBS.list({ prefix: "agent/" })).objects.map((o) => o.key).sort();

describe("old agent releases", () => {
  it("keeps the signed current version and the newest few once old files are past the grace period", async () => {
    for (const v of ["0.6.0", "0.7.0", "0.7.1", "0.7.2", "0.7.3", "0.8.0"]) await env.BLOBS.put(`agent/${v}/foxsync-linux-amd64`, "BIN" + v);
    await signedRelease('{"version":"0.8.0","files":{}}');
    // just uploaded: nothing is old enough yet
    expect(await pruneOldReleases(env, Date.now())).toBe(0);
    expect(await pruneOldReleases(env, Date.now() + OLD_RELEASE_GRACE_MS + 60_000)).toBe(2);
    expect(await keys()).toEqual([
      "agent/0.7.1/foxsync-linux-amd64",
      "agent/0.7.2/foxsync-linux-amd64",
      "agent/0.7.3/foxsync-linux-amd64",
      "agent/0.8.0/foxsync-linux-amd64",
      "agent/manifest.json",
      "agent/manifest.json.sig",
    ]);
  });

  it("deletes nothing when the manifest does not verify", async () => {
    await env.BLOBS.put("agent/0.7.0/foxsync-linux-amd64", "OLD");
    await signedRelease('{"version":"0.8.0","files":{}}');
    await env.BLOBS.put("agent/manifest.json", '{"version":"0.8.0","files":{"x":1}}'); // tampered
    expect(await pruneOldReleases(env, Date.now() + 10 * OLD_RELEASE_GRACE_MS)).toBe(0);
    expect(await keys()).toContain("agent/0.7.0/foxsync-linux-amd64");
  });
});
