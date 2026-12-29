// The nightly end of problem reports: apart from reports.ts so that gc.ts does not pull in the mail client.
export async function pruneReports(env: Env, now: number): Promise<number> {
  return (await env.DB.prepare("DELETE FROM problem_reports WHERE at < ?1").bind(now - 90 * 24 * 3600 * 1000).run()).meta.changes;
}
