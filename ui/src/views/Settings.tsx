import { backend, isLocal, local, useAsync } from "../store";
import type { LocalStatus, UpdateInfo } from "../types";
import { Banner, ErrorBox, Loading, PageHead, Pill } from "../ui";

const NEVER = [
  ["Passwords and saved logins", "logins.json, logins.db, key4.db, cert9.db"],
  ["Cookies and sessions", "cookies.sqlite, open tabs and windows (sessionstore)"],
  ["Form history and autofill", "formhistory.sqlite, autofill profiles"],
  ["Firefox Account and Sync data", "signedInUser.json and the account preferences"],
  ["Website storage and caches", "everything under storage/ except extension storage, cache folders"],
  ["Lock files and database journals", "lock, .parentlock, *-wal, *-shm"],
];

export function Settings({ status }: { status: LocalStatus | null }) {
  const pol = useAsync(async () => {
    if (isLocal()) return null;
    const r = await fetch("../policy", { cache: "no-store" });
    if (!r.ok) throw new Error("The server did not return its policy.");
    return (await r.json()) as { version: number; retention: { keep_all_days: number; keep_daily_days: number }; rules: { match: string; target: string; comment?: string }[] };
  }, []);
  // local mode: the agent verifies the signed release manifest; remote mode can only read the published version
  const upd = useAsync<UpdateInfo | null>(async () => {
    if (isLocal()) return local().update();
    const r = await fetch("../agent/manifest.json", { cache: "no-store" });
    if (!r.ok) return { current: "", error: "No agent release is published on the server yet." };
    const m = (await r.json()) as { version?: string; min_version?: string; published_at?: string };
    return { current: "", latest: m.version, min_version: m.min_version, published_at: m.published_at };
  }, []);
  const log = useAsync(async () => (isLocal() ? local().log() : []), []);
  const retention = status?.policy.retention ?? pol.data?.retention;
  const excluded = status?.policy.excluded ?? (pol.data?.rules ?? []).filter((r) => r.target === "exclude" && r.comment).map((r) => ({ match: r.match, why: r.comment! }));
  return (
    <>
      <PageHead title="Settings and about" />
      <section class="block" aria-label="Connection">
        <header>
          <h2>Connection</h2>
        </header>
        <div class="card pad">
          <dl class="kv">
            <dt>This app</dt>
            <dd>{backend.mode === "local" ? "Local app on this computer (can read your profile content)" : "Web app behind Cloudflare Access (sees metadata only)"}</dd>
            <dt>Server</dt>
            <dd class="mono">{status?.server || location.origin}</dd>
            {status && (
              <>
                <dt>This device</dt>
                <dd>
                  {status.device_name} <span class="muted mono small">{status.device_id}</span>
                </dd>
                <dt>Background sync</dt>
                <dd>
                  {status.daemon_running ? <Pill level="ok">Running</Pill> : <Pill level="warn">Not running</Pill>}
                  {!status.daemon_running && <span class="muted small"> Start it with <code>foxsync install-service</code> so profiles sync while you browse.</span>}
                </dd>
                <dt>Linked profiles</dt>
                <dd>{status.linked}</dd>
              </>
            )}
            <dt>Agent version</dt>
            <dd>
              {status ? (
                <>
                  <span class="mono">{status.version}</span>
                  {status.commit && status.commit !== "unknown" && <span class="muted mono small"> ({status.commit})</span>}
                </>
              ) : (
                <span class="muted">Shown in the local app (foxsync ui); each computer runs its own agent.</span>
              )}
            </dd>
            <dt>Latest on the server</dt>
            <dd>
              {upd.loading && <Loading what="Checking…" />}
              {upd.data?.latest && (
                <>
                  <span class="mono">{upd.data.latest}</span>
                  {upd.data.published_at && <span class="muted small"> (published {upd.data.published_at.slice(0, 10)})</span>}{" "}
                  {upd.data.unsupported ? (
                    <Pill level="bad">Unsupported: update now</Pill>
                  ) : upd.data.newer ? (
                    <Pill level="warn">Update available</Pill>
                  ) : status && !upd.data.error ? (
                    <Pill level="ok">Up to date</Pill>
                  ) : null}
                  {upd.data.newer && <div class="small muted">Run <code>foxsync update</code>. The background service also updates itself daily unless the server policy switches that off.</div>}
                </>
              )}
              {upd.data?.error && <span class="muted small">{upd.data.error}</span>}
              {upd.error && <span class="muted small">Could not check: {upd.error.message}</span>}
              {upd.data && upd.data.signing_configured === false && <div class="small muted">Self-update is off until the release signing key is set up (see docs/DEPLOY.md).</div>}
              {upd.data?.dev && <div class="small muted">This is a development build; it does not self-update.</div>}
            </dd>
          </dl>
        </div>
      </section>

      <section class="block" aria-label="What is synced">
        <header>
          <h2>What is never synced</h2>
          <span class="sub">Enforced in the agent, whatever the server policy says</span>
        </header>
        <div class="card pad">
          <p>
            <strong>Passwords, cookies and sessions are never synced.</strong> Use a password manager for logins. Everything that is synced is encrypted on your computer before upload; the server never sees plain content.
          </p>
          <ul class="small">
            {NEVER.map(([a, b]) => (
              <li key={a}>
                <strong>{a}</strong> <span class="muted">({b})</span>
              </li>
            ))}
          </ul>
          {excluded.length > 0 && (
            <details>
              <summary>Also excluded by policy ({excluded.length})</summary>
              <ul class="small">
                {excluded.map((e) => (
                  <li key={e.match}>
                    <code>{e.match}</code> <span class="muted">{e.why}</span>
                  </li>
                ))}
              </ul>
            </details>
          )}
          {pol.loading && !isLocal() && <Loading what="Reading the server's policy…" />}
          {pol.error && <ErrorBox error={pol.error} retry={pol.reload} />}
          {retention && (
            <p class="small muted" style="margin-top:10px">
              History is kept in full for {retention.keep_all_days} days, then one version per day for {retention.keep_daily_days} days.
            </p>
          )}
        </div>
      </section>

      {isLocal() && (
        <section class="block" aria-label="Background sync log">
          <header>
            <h2>Background sync log</h2>
            <span class="sub">Ids and counts only, never content</span>
          </header>
          {log.error && <ErrorBox error={log.error} retry={log.reload} />}
          {log.data && log.data.length === 0 && <Banner level="info" title="No log yet">The background sync has not run on this computer, or has written nothing yet.</Banner>}
          {log.data && log.data.length > 0 && <pre class="logbox" tabIndex={0}>{log.data.join("\n")}</pre>}
          <p>
            <button class="btn sm" onClick={log.reload}>
              Refresh log
            </button>
          </p>
        </section>
      )}
    </>
  );
}
