import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import { DAILY_CRON, JOBS_CRON } from "../../src/jobs";

describe("crons", () => {
  it("wrangler.toml has exactly the two that scheduled() knows", () => {
    const toml = readFileSync(resolve(import.meta.dirname, "../../wrangler.toml"), "utf8");
    const crons = /^crons = (\[.*\])$/m.exec(toml)?.[1];
    expect(JSON.parse(crons ?? "[]")).toEqual([DAILY_CRON, JOBS_CRON]);
  });
});
