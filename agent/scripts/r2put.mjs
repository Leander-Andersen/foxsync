// Test helper: puts several files into the local worker's R2 in one process (one "wrangler r2 object put" per file
// costs seconds each). Usage: node r2put.mjs <worker dir> <persist dir> [<key> <file> <content type>]...
import { createRequire } from "node:module";
import { readFileSync } from "node:fs";
import path from "node:path";

const [worker, persist, ...rest] = process.argv.slice(2);
const { getPlatformProxy } = createRequire(path.resolve(worker, "package.json"))("wrangler");
const proxy = await getPlatformProxy({ configPath: path.resolve(worker, "wrangler.toml"), persist: { path: path.join(persist, "v3") }, remoteBindings: false });
for (let i = 0; i + 2 < rest.length; i += 3) {
  await proxy.env.BLOBS.put(rest[i], readFileSync(rest[i + 1]), { httpMetadata: { contentType: rest[i + 2] } });
}
await proxy.dispose();
process.exit(0);
