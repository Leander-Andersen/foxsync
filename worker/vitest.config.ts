import { mkdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { cloudflareTest, readD1Migrations } from "@cloudflare/vitest-pool-workers";
import { defineConfig } from "vitest/config";

// the assets directory must exist even when the GUI has not been built
mkdirSync(path.join(import.meta.dirname, "../ui/dist"), { recursive: true });

// wrangler bundles *.pem and the doctor scripts as text (wrangler.toml [[rules]]); mirror that for vite
const pemAsText = {
  name: "pem-as-text",
  enforce: "pre" as const,
  load(id: string) {
    if (id.endsWith(".pem") || id.endsWith(".sig") || /\/scripts\/doctor\.(sh|ps1)$/.test(id)) return `export default ${JSON.stringify(readFileSync(id, "utf8"))};`;
    return undefined;
  },
};

const sqlAsText = {
  name: "sql-as-text",
  enforce: "pre" as const,
  load(id: string) {
    if (id.endsWith(".sql")) return `export default ${JSON.stringify(readFileSync(id, "utf8"))};`;
    return undefined;
  },
};

export default defineConfig({
  test: {
    projects: [
      {
        plugins: [
          pemAsText,
          sqlAsText,
          cloudflareTest(async () => {
            const migrations = await readD1Migrations(path.join(import.meta.dirname, "migrations"));
            return {
              wrangler: { configPath: "./wrangler.toml" },
              miniflare: {
                d1Databases: ["DIAG_DB"],
                bindings: {
                  TEST_MIGRATIONS: migrations,
                  DEV_BYPASS_ACCESS: "true",
                  DEV_BYPASS_LOCAL_ONLY: "this-is-a-local-dev-server",
                  // wrangler.toml carries the production AUD; the dev bypass is refused while one is set
                  ACCESS_AUD: "",
                  // usage counts are written at once: a test waits for what a request started
                  METER_DELAY_MS: "0",
                  // example.org only: never a real address
                  BOOTSTRAP_ADMINS: "boot@example.org, Boot2@Example.org",
                },
              },
            };
          }),
        ],
        test: {
          name: "workers",
          include: ["test/workers/**/*.test.ts"],
          setupFiles: ["./test/workers/setup.ts"],
          // only a guard against a hang: with every file running at once, a test of 2 s alone can pass 5 s
          testTimeout: 30_000,
        },
      },
      {
        plugins: [pemAsText, sqlAsText],
        test: {
          name: "node",
          environment: "node",
          include: ["test/node/**/*.test.ts"],
        },
      },
    ],
  },
});
