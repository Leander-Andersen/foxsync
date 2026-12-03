import { useState } from "preact/hooks";
import { clockSec } from "../format";
import { backend, isLocal, local, toast, useAsync } from "../store";
import type { LocalStatus, UpdateInfo } from "../types";
import type { SyncSettings } from "../types";
import { Banner, ErrorBox, Loading, PageHead, Pill, RefreshBar, Spinner, useAction } from "../ui";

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
      <SyncSchedule />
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

/** Account-wide sync schedule, managed in the web app and read by every computer's background sync. */
function SyncSchedule() {
  const st = useAsync(() => backend.settings(), []);
  const [savedAt, setSavedAt] = useState<number | null>(null);
  return (
    <section class="block" aria-label="Sync schedule">
      <header>
        <h2>Sync schedule</h2>
        <span class="sub">For every computer of this account. Each computer picks a change up within about a minute, without a restart.</span>
        <span class="right">
          <RefreshBar onRefresh={st.reload} loading={st.loading} updatedAt={st.updatedAt} />
        </span>
      </header>
      {st.error && <ErrorBox error={st.error} retry={st.reload} what="Could not load the sync settings" />}
      {st.data && <ScheduleForm key={JSON.stringify([st.data.push_every_min, st.data.poll_every_min, st.data.paused])} s={st.data} savedAt={savedAt} onSaved={() => (setSavedAt(Date.now()), st.reload())} />}
    </section>
  );
}

function ScheduleForm({ s, savedAt, onSaved }: { s: SyncSettings; savedAt: number | null; onSaved: () => void }) {
  const defs = s.defaults ?? { push_every_min: 10, poll_every_min: 3 };
  const [push, setPush] = useState(s.push_every_min === null ? "" : String(s.push_every_min));
  const [poll, setPoll] = useState(s.poll_every_min === null ? "" : String(s.poll_every_min));
  const [paused, setPaused] = useState(s.paused);
  const a = useAction();
  const pb = s.bounds?.push_every_min ?? [1, 240];
  const lb = s.bounds?.poll_every_min ?? [1, 60];
  const num = (v: string) => (v.trim() === "" ? null : Number(v));
  const bad = (v: string, b: number[]) => v.trim() !== "" && (!Number.isInteger(Number(v)) || Number(v) < b[0]! || Number(v) > b[1]!);
  const invalid = bad(push, pb) || bad(poll, lb);
  const save = async () => {
    const r = await a.run(() => backend.setSettings({ push_every_min: num(push), poll_every_min: num(poll), paused }));
    if (r) {
      toast("Sync schedule saved. Computers pick it up within about a minute.");
      onSaved();
    }
  };
  return (
    <div class="card pad stack" data-testid="sync-schedule">
      <div class="grid cols-2">
        <label class="field">
          Upload while a browser is open: every
          <span class="row">
            <input class="input" style="max-width:6em" type="number" min={pb[0]} max={pb[1]} placeholder={String(defs.push_every_min)} value={push} onInput={(e) => setPush((e.target as HTMLInputElement).value)} data-testid="push-every" aria-label="Upload interval in minutes" /> min
          </span>
          <span class="hint">Empty = the default ({defs.push_every_min} min). Allowed {pb[0]} to {pb[1]}.</span>
          {s.effective_push && <span class="hint">This computer uses {s.effective_push.minutes} min ({s.effective_push.source}).</span>}
        </label>
        <label class="field">
          Check for changes: every
          <span class="row">
            <input class="input" style="max-width:6em" type="number" min={lb[0]} max={lb[1]} placeholder={String(defs.poll_every_min)} value={poll} onInput={(e) => setPoll((e.target as HTMLInputElement).value)} data-testid="poll-every" aria-label="Check interval in minutes" /> min
          </span>
          <span class="hint">Empty = the default ({defs.poll_every_min} min). Allowed {lb[0]} to {lb[1]}.</span>
          {s.effective_poll && <span class="hint">This computer uses {s.effective_poll.minutes} min ({s.effective_poll.source}).</span>}
        </label>
      </div>
      <label class="row">
        <input type="checkbox" checked={paused} onChange={(e) => setPaused((e.target as HTMLInputElement).checked)} data-testid="pause-all" /> Pause all syncing on every computer of this account
      </label>
      {paused && <div class="muted small">Computers keep checking this page's settings, but upload and download nothing until you untick this. A manual "Sync now" on a computer still works.</div>}
      {isLocal() && s.fetched_at ? (
        <div class="muted small">
          Last read from the server at {clockSec(s.fetched_at)}
          {s.offline ? " (the server could not be reached just now; these are the last known values)" : ""}.
        </div>
      ) : null}
      <div class="row">
        <button class="btn primary" data-testid="save-schedule" disabled={a.busy || invalid} onClick={save}>
          {a.busy && <Spinner label="Saving" />} Save
        </button>
        {invalid && <span class="muted small">Use whole minutes within the allowed range.</span>}
        {savedAt && <span class="muted small" data-testid="schedule-saved">Saved at {clockSec(savedAt)}</span>}
      </div>
      {a.error && <ErrorBox error={a.error} what="Could not save" />}
    </div>
  );
}
