import { exactTime } from "../time";
import { openReport } from "../reportOpen";
import type { ComponentChildren } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";
import { quotaBytes } from "../errors";
import { OPEN_APP, clock, clockSec, plural, shortId } from "../format";
import { parseLog } from "../logparse";
import { backend, isAdmin, isLocal, local, refresh, toast, useAsync, useOverview } from "../store";
import type { DeviceAutoUpdate, LocalStatus, SetupState, UpdateInfo, Usage } from "../types";
import type { SyncSettings } from "../types";
import { Banner, Chip, CopyButton, ErrorBox, Loading, PageHead, Pill, RefreshBar, Spinner, useAction } from "../ui";
import { PrivacyCard } from "./privacy";
import { safeApproveUrl } from "./Setup";
import { Uninstall } from "./Uninstall";
import { HealthSettings } from "./health";
import { SignInSetting } from "./SignIn";
import { DiagSetting } from "./Diagnostics";

const NEVER = [
  ["Passwords and saved logins", "logins.json, logins.db, key4.db, cert9.db"],
  ["Cookies and sessions", "cookies.sqlite, open tabs and windows (sessionstore)"],
  ["Form history and autofill", "formhistory.sqlite, autofill profiles"],
  ["Firefox Account and Sync data", "signedInUser.json and the account settings"],
  ["Data of add-ons you sign in to", "Password managers (Bitwarden, 1Password, LastPass, Proton Pass, KeePassXC-Browser and others), authenticators, crypto wallets and VPNs: the add-on syncs, its own storage (sign-in, keys, vault) does not. What an add-on keeps in storage.sync still syncs"],
  ["Website storage and caches", "everything under storage/ except add-on storage, cache folders"],
  ["Lock files and database journals", "lock, .parentlock, *-wal, *-shm"],
];

/** Background sync state; when the owner removed the service on purpose it offers the same as `foxsync install-service`. */
function BackgroundSync({ status }: { status: LocalStatus }) {
  const a = useAction();
  const [done, setDone] = useState(false);
  const off = !!status.service_optout && !done;
  // the overview is read again after Resume; the status this page was given is from when the app opened
  const { data: ov } = useOverview();
  const paused = ov?.paused ?? status.paused;
  const resume = async () => {
    if ((await a.run(async () => (await local().resume(), true))) !== undefined) {
      toast("Syncing is on again.");
      await refresh();
    }
  };
  const enable = async () => {
    if ((await a.run(() => local().enableBackgroundSync())) !== undefined) {
      setDone(true);
      toast("Background sync is turned on.");
    }
  };
  return (
    <>
      {status.daemon_running ? <Pill level="ok">Running</Pill> : <Pill level="warn">Not running</Pill>}
      {paused && (
        <div class="small" style="margin-top:var(--s2)" data-testid="paused-settings">
          Syncing is paused on this computer.{" "}
          <button class="btn sm primary" disabled={a.busy} onClick={resume}>
            Resume
          </button>
        </div>
      )}
      {!status.daemon_running && !off && !paused && !done && (
        <p class="small">
          Nothing is synced by itself until it runs.{" "}
          <button class="btn" data-testid="start-background" disabled={a.busy} onClick={enable}>
            {a.busy && <Spinner label="Starting" />} Start it
          </button>
        </p>
      )}
      {off && (
        <p class="small">
          <span class="muted">You turned background sync off, so foxsync leaves it off.</span>{" "}
          <button class="btn" data-testid="enable-background-sync" disabled={a.busy} onClick={enable}>
            {a.busy && <Spinner label="Turning on" />} Turn background sync back on
          </button>
        </p>
      )}
      {a.error && <ErrorBox error={a.error} retry={a.clear} what="Could not turn background sync on" />}
    </>
  );
}

/** Where an effective value comes from, in words without nested parentheses ("account setting (website)" becomes "the account setting from the website"). */
function srcText(s: string): string {
  const m = /^(.*?)\s*\((.*)\)\s*$/.exec(s);
  return m ? `the ${m[1]} from the ${m[2]}` : s.startsWith("this ") || s.startsWith("built-in") ? "the " + s.replace(/^this /, "") : s;
}

/** "foxsync keeps the last 10 versions, and older ones less often, for up to 2 years." from the account's retention. */
function retentionText(u: Usage | undefined): string | null {
  const r = u?.retention?.rules;
  if (!u || !r) return null;
  const span = (n: number, days: number): [number, string] => [n * days, ""];
  const longest = Math.max(span(r.keep_daily, 1)[0], span(r.keep_weekly, 7)[0], span(r.keep_monthly, 30.4)[0], span(r.keep_yearly, 365)[0]);
  const words = longest >= 720 ? plural(Math.round(longest / 365), "year") : longest >= 60 ? plural(Math.round(longest / 30.4), "month") : plural(Math.round(longest), "day");
  const keep =
    r.keep_last || r.keep_hourly || longest
      ? `foxsync keeps the last ${plural(r.keep_last, "version")}${longest ? `, and older ones less often, for up to ${words}` : ""}.`
      : "foxsync keeps every version.";
  return keep + (u.storage_bytes_limit > 0 ? ` You can store ${quotaBytes(u.storage_bytes_limit)}.` : "");
}

/** The server got a new address (design 91): approved there like a new computer, nothing changes before that. */
function ChangeAddress({ current }: { current: string }) {
  const [st, setSt] = useState<SetupState | null>(null);
  const [open, setOpen] = useState(false);
  const [server, setServer] = useState("");
  const a = useAction();
  const waiting = useRef(false);
  const load = async () => {
    try {
      setSt(await local().setup());
    } catch {
      /* the next poll asks again */
    }
  };
  const ob = st?.onboarding;
  const running = !!ob?.changing;
  useEffect(() => {
    void load();
  }, []);
  useEffect(() => {
    if (!running) return;
    const t = setInterval(() => void load(), 1500);
    return () => clearInterval(t);
  }, [running]);
  useEffect(() => {
    if (running) waiting.current = true;
    // approved: everything on the page is about the new address, and another account is asked about first
    else if (waiting.current && ob && ["done", "key_wait", "other_account", "revoked"].includes(ob.state)) window.location.reload();
  }, [running, ob?.state]);
  const call = async (f: () => Promise<void>) => {
    await a.run(f);
    await load();
  };
  const submit = () => server.trim() && call(() => local().setupChange(server.trim()));
  const cancel = () => {
    waiting.current = false;
    setOpen(false);
    void call(() => local().setupCancel());
  };
  const twice = (
    <p class="muted small">
      If the new address is the same server and account, this computer is then listed twice under <a href="#/devices">Computers</a>: remove the old entry there.
    </p>
  );
  if (!open && !running)
    return (
      <p style="margin-top:var(--s3)">
        <button class="btn" data-testid="change-server" onClick={() => setOpen(true)}>
          Change address…
        </button>
      </p>
    );
  const link = safeApproveUrl(ob?.approve_url, ob?.server ?? "");
  const form = !running || ob?.state === "error";
  return (
    <div class="stack" style="margin-top:var(--s4)" data-testid="change-server-panel">
      {form ? (
        <>
          <p>
            Use this when your server moved. foxsync checks that a foxsync server answers at the new address, then you approve this computer there. Profiles, settings and the encryption key stay, and nothing changes before the approval.
          </p>
          <label class="field">
            New server address
            <input class="input mono" value={server} spellcheck={false} placeholder="https://foxsync.example.com" onInput={(e) => setServer((e.target as HTMLInputElement).value)} onKeyDown={(e) => e.key === "Enter" && submit()} />
          </label>
          {ob?.changing && ob.state === "error" && <Banner level="bad" title={ob.message ?? "Could not reach the server."}>The address was not changed.</Banner>}
          {twice}
          <div class="row">
            <button class="btn primary" disabled={a.busy || !server.trim()} onClick={submit}>
              {a.busy && <Spinner />} Continue
            </button>
            <button class="btn" onClick={cancel}>
              Keep {current}
            </button>
          </div>
        </>
      ) : ob?.state === "waiting_approval" ? (
        <>
          <p>
            Approve this computer at <code>{ob.server}</code>. Check that the code there matches this one.
          </p>
          <div class="bigcode" data-testid="approve-code">
            {ob.user_code}
          </div>
          <div class="row">
            {link && (
              <a class="btn primary" href={link} target="_blank" rel="noopener noreferrer" data-testid="approve-link">
                Open the approval page
              </a>
            )}
            <CopyButton text={ob.user_code ?? ""} label="Copy code" size="" />
            <button class="btn" onClick={cancel}>
              Keep {current}
            </button>
          </div>
          {twice}
        </>
      ) : ob?.state === "denied" || ob?.state === "expired" ? (
        <>
          <Banner level="warn" title={ob.message ?? "The request was not approved."}>
            The address was not changed.
          </Banner>
          <div class="row">
            <button class="btn primary" disabled={a.busy} onClick={() => call(() => local().setupStart())}>
              Get a new code
            </button>
            <button class="btn" onClick={cancel}>
              Keep {current}
            </button>
          </div>
        </>
      ) : (
        <Loading what={`Asking ${ob?.server ?? "the new address"}…`} />
      )}
      {a.error && <ErrorBox error={a.error} what="Could not use that address" />}
    </div>
  );
}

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
    if (!r.ok) return { current: "", error: `HTTP ${r.status}` };
    const m = (await r.json()) as { version?: string; min_version?: string; published_at?: string };
    return { current: "", latest: m.version, min_version: m.min_version, published_at: m.published_at };
  }, []);
  const { data: ovData } = useOverview();
  const retentionLine = retentionText(ovData?.account?.usage);
  const excluded = status?.policy.excluded ?? (pol.data?.rules ?? []).filter((r) => r.target === "exclude" && r.comment).map((r) => ({ match: r.match, why: r.comment! }));
  return (
    <>
      <PageHead title="Settings" sub={status ? "What is under All computers is shared by all of them; what is under This computer only changes this one." : "These settings are for all your computers."} />

      <section class="sgroup" aria-labelledby="group-all" data-testid="group-all">
        <header class="sgroup-head">
          <h2 id="group-all">All computers</h2>
          <p class="muted">Every computer follows these within about a minute.</p>
        </header>
        <SyncSchedule>
          <DiagSetting />
        </SyncSchedule>
      </section>

      {status ? (
        <section class="sgroup" aria-labelledby="group-this" data-testid="group-this">
          <header class="sgroup-head">
            <h2 id="group-this">This computer</h2>
            <p class="muted">Only {status.device_name}.</p>
          </header>
          <section class="block" aria-label="Background sync">
            <header>
              <h3>Syncing in the background</h3>
            </header>
            <div class="card pad">
              <BackgroundSync status={status} />
              <SignInSetting status={status} />
            </div>
          </section>
          <HealthSettings />
          <section class="block" aria-label="Server address">
            <header>
              <h3>Server</h3>
            </header>
            <div class="card pad">
              <span class="mono wrapany">{status.server}</span>
              <ChangeAddress current={status.server} />
            </div>
          </section>
          <DeviceUpdates info={upd.data} />
          <TrashRetention />
          <section class="block" aria-label="Report a problem">
            <header>
              <h3>Report a problem</h3>
            </header>
            <div class="card pad">
              <p class="muted">Something went wrong? Tell the server's administrator, with what foxsync knows about that time. You see it all before it goes.</p>
              <button type="button" class="btn" data-testid="report-settings" onClick={() => openReport()}>
                Report a problem
              </button>
            </div>
          </section>
          <section class="block" aria-label="Uninstall foxsync">
            <header>
              <h3>Uninstall foxsync</h3>
            </header>
            <Uninstall />
          </section>
        </section>
      ) : (
        <p class="muted small" style="margin-top:var(--s5)">
          What belongs to one computer (its updates, its trash, a pause made on it, uninstalling) is in foxsync on that computer: {OPEN_APP}.
        </p>
      )}

      <details class="block technical" data-testid="about">
        <summary>About foxsync</summary>
        <section class="block" aria-label="What is synced">
          <div class="card pad">
            <p>
              <strong>Passwords, cookies, open tabs and form entries are never synced.</strong> Everything that is synced is encrypted on your computer first; the server cannot read it.
            </p>
            {retentionLine && (
              <p class="small muted" data-testid="retention-line">
                {retentionLine}
                {isAdmin() && (
                  <>
                    {" "}
                    <a href="#/admin/retention">Change it under Admin, Default settings</a>.
                  </>
                )}
              </p>
            )}
            <details data-testid="never-details">
              <summary>Details: what stays on each computer</summary>
              <p class="small">
                Use a password manager for logins: its add-on is synced without its data, so sign in to it once on each computer. The same goes for known authenticator, crypto wallet and VPN add-ons; set up a wallet or authenticator on each computer yourself. Other add-ons keep their data when they sync, including any sign-in they hold.
              </p>
              <ul class="small">
                {NEVER.map(([a, b]) => (
                  <li key={a}>
                    <strong>{a}</strong> <span class="muted">({b})</span>
                  </li>
                ))}
                {excluded.map((e) => (
                  <li key={e.match}>
                    <code class="wrapany">{e.match}</code> <span class="muted">{e.why}</span>
                  </li>
                ))}
              </ul>
              {pol.loading && !isLocal() && <Loading what="Reading the server's rules…" />}
              {pol.error && <ErrorBox error={pol.error} retry={pol.reload} />}
            </details>
          </div>
        </section>
        <section class="block" aria-label="Server">
          <header>
            <h3>Version and server</h3>
          </header>
          <div class="card pad">
            <dl class="kv">
              <dt>You are using</dt>
              <dd>{backend.mode === "local" ? "foxsync on this computer (it can read your profiles)" : "The website (it cannot read your profiles)"}</dd>
              <dt>Server</dt>
              <dd class="mono">{status?.server || location.origin}</dd>
              {upd.data?.target && (
                <>
                  <dt>This computer</dt>
                  <dd class="mono" data-testid="this-version">{upd.data.current}</dd>
                  {upd.data.channel_text && (
                    <>
                      <dt>Update channel</dt>
                      <dd data-testid="update-channel">{upd.data.channel_text}</dd>
                    </>
                  )}
                  <dt>Server target</dt>
                  <dd data-testid="server-target">
                    <span class="mono">{upd.data.target}</span>
                    {upd.data.rollback ? <span class="muted small"> (the administrator asks for a roll back)</span> : null}
                  </dd>
                  <dt>Status</dt>
                  <dd data-testid="update-status">
                    <Pill level={upd.data.status === "up_to_date" ? "ok" : upd.data.status === "refused" ? "bad" : "warn"}>{upd.data.status_text}</Pill>
                  </dd>
                </>
              )}
              <dt>Latest on the server</dt>
              <dd>
                {upd.loading && <Loading what="Checking…" />}
                {upd.data?.latest && (
                  <>
                    <span class="mono">{upd.data.latest}</span>
                    {upd.data.published_at && <span class="muted small"> (published {upd.data.published_at.slice(0, 10)})</span>}{" "}
                    {upd.data.unsupported ? (
                      <Pill level="bad" title="This computer runs a version the server no longer accepts. Update it now.">Unsupported: update now</Pill>
                    ) : upd.data.newer ? (
                      <Pill level="warn" title="A newer release is published on the server.">Update available</Pill>
                    ) : status && !upd.data.error ? (
                      <Pill level="ok" title="This computer runs the newest published release.">Up to date</Pill>
                    ) : null}
                    {upd.data.newer && <div class="small muted" data-testid="update-hint">{isLocal() ? "Use Install under Updates above once it is offered there" : "Each computer can install it from its own foxsync, under Settings"} . With automatic updates on, it happens by itself.</div>}
                  </>
                )}
                {(upd.data?.error || upd.error) && (
                  <span class="muted small">
                    The newest version cannot be checked right now.
                    <details>
                      <summary>Details</summary>
                      <div>{upd.data?.error ?? upd.error?.message}</div>
                    </details>
                  </span>
                )}
                {upd.data && upd.data.signing_configured === false && <div class="small muted">Self-update is off until the release signing key is set up (see docs/DEPLOY.md).</div>}
                {upd.data?.dev && <div class="small muted">This is a development build; it does not self-update.</div>}
              </dd>
            </dl>
            {status && (
              <p class="muted small wrapany">
                Version of this computer: <span class="mono">{status.version}</span>
                {status.commit && status.commit !== "unknown" && <span class="mono"> ({status.commit})</span>} · {plural(status.linked, "profile")} synced here · id <span class="mono">{status.device_id}</span>
              </p>
            )}
          </div>
        </section>

        {status && <SyncLog />}
      </details>

      <PrivacyCard />
    </>
  );
}

/** Background sync log of this computer as a table; "Show raw" switches to the original text. */
function SyncLog() {
  const log = useAsync(() => local().log(), []);
  const { data: ov } = useOverview();
  const [onlyProblems, setOnlyProblems] = useState(false);
  const [raw, setRaw] = useState(false);
  const names = new Map((ov?.profiles ?? []).map((p) => [p.id, p.name]));
  const rows = parseLog(log.data ?? []);
  const shown = onlyProblems ? rows.filter((r) => r.problem) : rows;
  if (log.error)
    return (
      <section class="block" aria-label="Background sync log">
        <ErrorBox error={log.error} retry={log.reload} what="Could not read the log" />
      </section>
    );
  if (!log.data || rows.length === 0) return null; // nothing logged yet: no empty heading
  return (
    <section class="block" aria-label="Background sync log" data-testid="sync-log">
      <header>
        <h3>Background sync log</h3>
        <span class="sub">Ids and counts only, never content. Newest first.</span>
      </header>
      <div class="toolbar">
        <label class="row small">
          <input type="checkbox" checked={onlyProblems} onChange={(e) => setOnlyProblems((e.target as HTMLInputElement).checked)} data-testid="log-problems" /> Problems only
        </label>
        <label class="row small">
          <input type="checkbox" checked={raw} onChange={(e) => setRaw((e.target as HTMLInputElement).checked)} data-testid="log-raw" /> Show raw
        </label>
        <button class="btn sm" onClick={log.reload}>
          Refresh log
        </button>
      </div>
      {raw ? (
        <pre class="logbox" tabIndex={0}>{shown.slice().reverse().map((r) => r.raw).join("\n")}</pre>
      ) : shown.length === 0 ? (
        <p class="muted small">No problems in the last {plural(rows.length, "log line")}.</p>
      ) : (
        <div class="card scroll-x logtable">
          <table class="t stackable">
            <thead>
              <tr>
                <th>Time</th>
                <th>Profile</th>
                <th>Browser</th>
                <th>Result</th>
                <th>Message</th>
              </tr>
            </thead>
            <tbody>
              {shown.map((r, i) => (
                <tr key={i} data-testid="log-row">
                  <td data-label="Time" class="nowrap" title={exactTime(r.at)}>
                    {clock(r.at)}
                  </td>
                  <td data-label="Profile">{r.profile ? names.get(r.profile) ?? shortId(r.profile) : <span class="muted">-</span>}</td>
                  <td data-label="Browser">{r.family ? <Chip family={r.family} /> : <span class="muted">-</span>}</td>
                  <td data-label="Result">
                    <Pill level={r.level === "error" ? "bad" : r.level === "warn" ? "warn" : "ok"} title={r.tip}>
                      {r.result}
                    </Pill>
                  </td>
                  <td data-label="Message">
                    {r.msg}
                    {r.detail && <div class="muted small">{r.detail}</div>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

/** Account-wide settings, managed on the website and in the app, read by every computer's background sync. */
function SyncSchedule({ children }: { children: ComponentChildren }) {
  // what was just ticked, until the server has said the same: the box must not jump back meanwhile
  const [ticked, setTicked] = useState<boolean | null>(null);
  const st = useAsync(() => backend.settings(), []);
  const [savedAt, setSavedAt] = useState<number | null>(null);
  const a = useAction();
  // applies at once: no Save button to forget
  const set = async (patch: Record<string, unknown>, done: string) => {
    if (!(await a.run(() => backend.setSettings(patch)))) return false;
    toast(done);
    st.reload();
    await refresh();
    return true;
  };
  const s = st.data;
  return (
    <>
      {st.error && <ErrorBox error={st.error} retry={st.reload} what="Could not load the settings" />}
      {s && (
        <>
          <section class="block" aria-label="Pause syncing">
            <header>
              <h3>Pause syncing</h3>
            </header>
            <div class="card pad stack">
              <p data-testid="pause-state">{s.paused ? "Syncing is paused: no computer uploads or downloads by itself." : "Syncing is on."}</p>
              <div class="row">
                <button class={"btn" + (s.paused ? " primary" : "")} data-testid="pause-all" disabled={a.busy} onClick={() => set({ paused: !s.paused }, s.paused ? "Syncing is on again." : "Syncing is paused on every computer.")}>
                  {s.paused ? "Resume syncing" : "Pause syncing on all computers"}
                </button>
              </div>
            </div>
          </section>
          <section class="block" aria-label="Automatic updates">
            <header>
              <h3>Automatic updates</h3>
            </header>
            <div class="card pad stack">
              <label class="row">
                <input type="checkbox" checked={ticked ?? s.auto_update ?? true} disabled={a.busy} onChange={(e) => {
                    const on = (e.target as HTMLInputElement).checked;
                    setTicked(on);
                    void set({ auto_update: on }, "Saved. Computers pick it up within about a minute.").then((ok) => ok || setTicked(null));
                  }} data-testid="auto-update" /> Install updates automatically on every computer
              </label>
              <p class="muted small">When off, a computer shows "Update available" with an Install button.</p>
            </div>
          </section>
          {a.error && <ErrorBox error={a.error} what="Could not save" />}
        </>
      )}
      {children}
      {s && (
        <section class="block" aria-label="Sync schedule">
          <header>
            <h3>How often</h3>
            <span class="right">
              <RefreshBar onRefresh={st.reload} loading={st.loading} updatedAt={st.updatedAt} />
            </span>
          </header>
          <ScheduleForm key={JSON.stringify([s.push_every_min, s.poll_every_min])} s={s} savedAt={savedAt} onSaved={() => (setSavedAt(Date.now()), st.reload())} />
        </section>
      )}
    </>
  );
}

function ScheduleForm({ s, savedAt, onSaved }: { s: SyncSettings; savedAt: number | null; onSaved: () => void }) {
  const defs = s.defaults ?? { push_every_min: 10, poll_every_min: 3 };
  const [push, setPush] = useState(s.push_every_min === null ? "" : String(s.push_every_min));
  const [poll, setPoll] = useState(s.poll_every_min === null ? "" : String(s.poll_every_min));
  const a = useAction();
  const pb = s.bounds?.push_every_min ?? [1, 240];
  const lb = s.bounds?.poll_every_min ?? [1, 60];
  const num = (v: string) => (v.trim() === "" ? null : Number(v));
  const bad = (v: string, b: number[]) => v.trim() !== "" && (!Number.isInteger(Number(v)) || Number(v) < b[0]! || Number(v) > b[1]!);
  const invalid = bad(push, pb) || bad(poll, lb);
  const save = async () => {
    const r = await a.run(() => backend.setSettings({ push_every_min: num(push), poll_every_min: num(poll) }));
    if (r) {
      toast("Saved. Computers pick it up within about a minute.");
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
          {s.effective_push && <span class="hint"> This computer uses {s.effective_push.minutes} min, {srcText(s.effective_push.source)}.</span>}
        </label>
        <label class="field">
          Check for changes: every
          <span class="row">
            <input class="input" style="max-width:6em" type="number" min={lb[0]} max={lb[1]} placeholder={String(defs.poll_every_min)} value={poll} onInput={(e) => setPoll((e.target as HTMLInputElement).value)} data-testid="poll-every" aria-label="Check interval in minutes" /> min
          </span>
          <span class="hint">Empty = the default ({defs.poll_every_min} min). Allowed {lb[0]} to {lb[1]}.</span>
          {s.effective_poll && <span class="hint"> This computer uses {s.effective_poll.minutes} min, {srcText(s.effective_poll.source)}.</span>}
        </label>
      </div>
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

/** Whether the output of an install says that a program changed (`foxsync update` also answers "up to date"). */
const installed = (out: string[]) => out.some((l) => /^(updated |repaired:)|is already installed on disk/.test(l));

const DEVICE_LABEL: Record<DeviceAutoUpdate, string> = { account: "Use the account setting", always: "Always install automatically", never: "Never install automatically" };

/** Local GUI: this computer's own override of "install updates automatically", the effective value and a waiting update. */
function DeviceUpdates({ info }: { info: UpdateInfo | null }) {
  const st = useAsync(() => backend.settings(), []);
  const now = useAsync(() => local().status(), []);
  const a = useAction();
  const i = useAction();
  const [out, setOut] = useState<string[] | null>(null);
  const eff = st.data?.auto_update_effective;
  const pending = st.data?.update_pending;
  // Install is offered wherever another text sends the person here for it: a release the background sync noted, the
  // server refusing this version ("must update first"), or the target shown above waiting for the person.
  const tooOld = now.data?.quota?.quota === "agent_too_old";
  const version = pending?.version ?? (info?.status === "waiting" ? info.target : undefined);
  const setMode = async (mode: DeviceAutoUpdate) => {
    const r = await a.run(() => local().setDeviceAutoUpdate(mode));
    if (r) {
      toast("Saved for this computer only.");
      st.reload();
    }
  };
  const ch = st.data?.update_channel_effective;
  const install = async () => {
    const r = await i.run(() => local().installUpdate());
    if (r) {
      setOut(r);
      st.reload();
    }
  };
  return (
    <section class="block" aria-label="Updates">
      <header>
        <h3>Updates</h3>
        <span class="sub">Automatic updates for this computer</span>
      </header>
      {st.error && <ErrorBox error={st.error} retry={st.reload} what="Could not load the update settings" />}
      {eff && (
        <div class="card pad stack" data-testid="device-updates">
          <label class="field">
            On this computer{" "}
            <select class="input" style="max-width:20em" value={eff.device} disabled={a.busy} onChange={(e) => setMode((e.target as HTMLSelectElement).value as DeviceAutoUpdate)} data-testid="device-auto-update" aria-label="Automatic updates on this computer">
              {(Object.keys(DEVICE_LABEL) as DeviceAutoUpdate[]).map((m) => (
                <option key={m} value={m}>
                  {DEVICE_LABEL[m]}
                </option>
              ))}
            </select>
            <span class="hint">
              A work computer may need different behaviour than the rest of the account. Kept on this computer only. Now: updates are installed {eff.on ? "automatically" : "only when you choose"}, set by {srcText(eff.source)}.
            </span>
          </label>
          {ch && (
            <div class="field">
              Update channel: <span data-testid="channel-now">{ch.text}</span>
              <span class="hint">
                The server decides which release channel the computers follow (an administrator can set another for one account, to test). Switching from beta to main never downgrades; the computer stays on its build until main passes it.
              </span>
            </div>
          )}
          {eff.policy_off && <div class="muted small">The server owner switched automatic updates off for everyone; this overrides every setting.</div>}
          {pending || tooOld || info?.status === "waiting" ? (
            <div class="row" data-testid="update-pending">
              <Pill level="warn">{tooOld ? "Update needed" : "Update available"}</Pill> {version && <span class="mono">{version}</span>}
              <button class="btn primary" data-testid="install-update" disabled={i.busy} onClick={install}>
                {i.busy && <Spinner label="Installing" />} Install
              </button>
            </div>
          ) : (
            <div class="muted small">No update is waiting.</div>
          )}
          {out && (
            <div class="small" data-testid="install-output">
              {out.map((l) => (
                <div key={l} class="mono">
                  {l}
                </div>
              ))}
              {installed(out) && <div class="muted">Close and reopen foxsync windows to use the new version.</div>}
            </div>
          )}
          {i.error && <ErrorBox error={i.error} what="Could not install the update" />}
          {a.error && <ErrorBox error={a.error} what="Could not save" />}
        </div>
      )}
    </section>
  );
}

/** Local GUI: how long the trash keeps deleted profile folders on this computer (off by default: nothing is removed). */
function TrashRetention() {
  const st = useAsync(() => backend.settings(), []);
  const a = useAction();
  const [days, setDays] = useState<string | null>(null);
  const cur = st.data?.trash_days ?? 0;
  const shown = days ?? (cur > 0 ? String(cur) : "");
  const bad = shown.trim() !== "" && (!Number.isInteger(Number(shown)) || Number(shown) < 1 || Number(shown) > 3650);
  const save = async () => {
    const r = await a.run(() => local().setTrashDays(shown.trim() === "" ? null : Number(shown)));
    if (r) {
      toast(shown.trim() === "" ? "The trash is kept until you remove things by hand." : `Trashed profiles older than ${shown} days will be removed.`);
      setDays(null);
      st.reload();
    }
  };
  return (
    <section class="block" aria-label="Trash">
      <header>
        <h3>Trash</h3>
        <span class="sub">Deleted profile folders on this computer</span>
      </header>
      {st.error && <ErrorBox error={st.error} retry={st.reload} what="Could not load the trash setting" />}
      {st.data && (
        <div class="card pad stack" data-testid="trash-retention">
          <label class="field">
            Remove trashed profiles after
            <span class="row">
              <input class="input" style="max-width:6em" type="number" min={1} max={3650} placeholder="never" value={shown} onInput={(e) => setDays((e.target as HTMLInputElement).value)} data-testid="trash-days" aria-label="Days to keep trashed profiles" /> days
            </span>
            <span class="hint">
              Empty = never (the default): deleted profiles stay in the trash until you remove them yourself. When set, the background sync removes trash entries older than that once a day and logs each one. Kept on this computer only.
            </span>
          </label>
          <div class="row">
            <button class="btn primary" data-testid="save-trash-days" disabled={a.busy || bad || shown === (cur > 0 ? String(cur) : "")} onClick={save}>
              {a.busy && <Spinner label="Saving" />} Save
            </button>
            {bad && <span class="muted small">Use a whole number of days from 1 to 3650, or leave it empty.</span>}
          </div>
          {a.error && <ErrorBox error={a.error} what="Could not save" />}
        </div>
      )}
    </section>
  );
}

/** Overview banner (local GUI): a newer release is waiting and automatic installs are off. */
export function UpdateBanner() {
  const st = useAsync(() => local().status(), []);
  const i = useAction();
  const [out, setOut] = useState<string[] | null>(null);
  const p = st.data?.update_pending;
  if (!p && !out) return null;
  return (
    <div style="margin-bottom:12px" data-testid="update-banner">
      <Banner level="info" title={out ? (installed(out) ? "foxsync was updated" : "Nothing was installed") : `Update available: ${p!.version}`}>
        {out ? (
          out.join(" ")
        ) : (
          <>
            A newer version is ready. Updates are not installed automatically here.
            <div style="margin-top:8px">
              <button
                class="btn primary"
                data-testid="install-update-banner"
                disabled={i.busy}
                onClick={async () => {
                  const r = await i.run(() => local().installUpdate());
                  if (r) setOut(r);
                  st.reload();
                }}
              >
                {i.busy && <Spinner label="Installing" />} Install
              </button>
            </div>
            {i.error && <ErrorBox error={i.error} what="Could not install the update" />}
          </>
        )}
      </Banner>
    </div>
  );
}
