// Background work that does not wait for the nightly run: the cron JOBS_CRON calls runJobs and nothing else.
// A job first looks at one indexed row and returns at once when nothing waits, works until `until` at the latest, and
// takes a lease on what it works on, so that a page driving the same job cannot run it twice.
import { runDeletions } from "./accountDelete";
import { purgeOldHardwareDaily } from "./hardware";
import { step } from "./util";

/** The two crons of wrangler.toml (test/node/crons.test.ts holds them together). */
export const DAILY_CRON = "17 3 * * *";
export const JOBS_CRON = "*/10 * * * *";

/** How long one job may work per run. */
export const JOB_MS = 60_000;

export interface Job {
  name: string;
  run: (env: Env, until: number) => Promise<void>;
}

/** One line per job (account deletions, the mail queue, the login list). */
export const JOBS: Job[] = [
  { name: "account deletions", run: runDeletions },
  { name: "old hardware ids", run: (env) => purgeOldHardwareDaily(env) },
  // loaded when it runs: the node tests read this file, and the mail client needs the Workers runtime
  { name: "invites", run: async (env, until) => (await import("./invites")).runInviteJobs(env, until) },
];

/** Every job, one after the other; a failure is logged and the jobs after it still run. */
export async function runJobs(env: Env, jobs: Job[] = JOBS): Promise<void> {
  for (const j of jobs) await step(j.name, () => j.run(env, Date.now() + JOB_MS), undefined);
}
