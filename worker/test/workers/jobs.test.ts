// The two crons (the ten-minute one must not run the nightly cleanup 144 times a day) and the job list.
import { createExecutionContext, createScheduledController, waitOnExecutionContext } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterEach, describe, expect, it, vi } from "vitest";
import worker from "../../src/index";
import { DAILY_CRON, JOBS, JOBS_CRON, JOB_MS, runJobs } from "../../src/jobs";
import { baseEnv } from "./helpers";

const q = (sql: string, ...v: unknown[]) => env.DB.prepare(sql).bind(...v);

const names = JOBS.map((j) => j.name); // before the tests put their own in

afterEach(() => {
  JOBS.length = 0;
  vi.restoreAllMocks();
});

/** Runs one scheduled event and says whether the nightly work (it removes expired tokens) and the jobs ran. */
async function scheduled(cron?: string) {
  await q("INSERT OR REPLACE INTO access_tokens (token_hash, device_id, expires_at) VALUES ('cron-test', 'none', 1)").run();
  let jobs = 0;
  JOBS.splice(0, JOBS.length, { name: "count", run: async () => void jobs++ });
  const ctx = createExecutionContext();
  await worker.scheduled(createScheduledController(cron === undefined ? {} : { cron }), baseEnv(), ctx);
  await waitOnExecutionContext(ctx);
  const nightly = (await q("SELECT 1 AS x FROM access_tokens WHERE token_hash = 'cron-test'").first()) === null;
  return { nightly, jobs };
}

describe("scheduled()", () => {
  it("the daily cron does the nightly work and no jobs", async () => {
    expect(await scheduled(DAILY_CRON)).toEqual({ nightly: true, jobs: 0 });
  });
  it("the ten-minute cron runs the jobs and nothing else", async () => {
    expect(await scheduled(JOBS_CRON)).toEqual({ nightly: false, jobs: 1 });
  });
  it("another cron text, or none, does what it did before there were two", async () => {
    expect(await scheduled("0 0 1 1 *")).toEqual({ nightly: true, jobs: 0 });
    expect(await scheduled()).toEqual({ nightly: true, jobs: 0 });
  });
});

describe("runJobs", () => {
  it("lists its jobs", () => {
    expect(names).toEqual(["old hardware ids"]);
  });
  it("runs each in order with its deadline, also after one that fails", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const ran: string[] = [];
    const before = Date.now();
    await runJobs(baseEnv(), [
      { name: "one", run: async () => Promise.reject(new Error("boom")) },
      {
        name: "two",
        run: async (_env, until) => {
          expect(until).toBeGreaterThanOrEqual(before + JOB_MS);
          expect(until).toBeLessThanOrEqual(Date.now() + JOB_MS);
          ran.push("two");
        },
      },
    ]);
    expect(ran).toEqual(["two"]);
  });
});
