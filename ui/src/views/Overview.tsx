import { useEffect, useState } from "preact/hooks";
import { health, lastSync, liveDevices, variantRows, type Problem, type VRow, type VState } from "../derive";
import { clock, clockSec, plural, relTime } from "../format";
import { Banner, Chip, Empty, IconCheck, IconChevron, PageHead, Pill, RefreshBar, Spinner, StatusLine, Time, useAction } from "../ui";
import { backend, isLocal, local, refresh, remote, toast, useAsync, useOverview, useReport } from "../store";
import { SyncReportView, runSyncJob } from "../syncrun";
import { QuotaBanner } from "./Account";
import { UpdateBanner } from "./Settings";
import type { Layer, Overview as Ov, ProfileInfo } from "../types";
import { LAYERS } from "../types";

export function Overview({ problems }: { problems: Problem[] }) {
  const { data: ov, loading, updatedAt } = useOverview();
  const syncAll = useAction();
  const allReport = useReport("all");
  const [q, setQ] = useState("");
  const [only, setOnly] = useState(false);
  // devices of the account the server lists as waiting for a key; only this computer can be asked to share (local mode)
  const awaiting = useAsync(async () => (isLocal() ? local().awaiting() : []), []);
  useEffect(() => {
    if (!isLocal()) return;
    const t = setInterval(() => document.visibilityState === "visible" && awaiting.reload(), 15_000);
    return () => clearInterval(t);
  }, []);
  if (!ov) return null;
  const profiles = ov.profiles.filter((p) => !p.deleted_at);
  const waiting = awaiting.data ?? [];
  const bad = problems.filter((p) => p.level === "bad").length;
  const rows = profiles.map((p) => ({ p, rows: variantRows(ov, p.id) }));
  const shown = rows.filter(({ p, rows: r }) => (!q || p.name.toLowerCase().includes(q.toLowerCase())) && (!only || health(r, p).level !== "ok"));
  return (
    <>
      <PageHead title="Profiles" sub="Every logical profile, the browsers it runs in, and where it stands.">
        {isLocal() && (
          <button
            class="btn primary"
            data-testid="sync-all"
            disabled={syncAll.busy || ov.profiles.length === 0}
            onClick={() => syncAll.run((onP) => runSyncJob("all", "sync-all", {}, (j) => onP(j.progress)))}
          >
            {syncAll.busy && <Spinner label="Syncing" />} Sync all now
          </button>
        )}
        {!isLocal() && <AskToSync ov={ov} />}
        <RefreshBar onRefresh={() => refresh()} loading={loading} updatedAt={updatedAt} />
      </PageHead>
      {isLocal() && (
        <p class="muted small" data-testid="checked-line" style="margin:-6px 0 12px">
          This computer last checked with the server at <strong>{clock(ov.checked_at)}</strong>; last finished a sync at <strong>{clock(ov.last_sync_at)}</strong>.
        </p>
      )}
      {isLocal() && syncAll.busy && <ProgressNote lines={syncAll.progress} />}
      {isLocal() && allReport && !syncAll.busy && (
        <div style="margin-bottom:12px">
          <SyncReportView r={allReport} title="Sync all" />
        </div>
      )}
      {!isLocal() && <AskStatus ov={ov} allClear={problems.length === 0 && profiles.length > 0} />}

      {isLocal() && <UpdateBanner />}
      {isLocal() && <QuotaBanner />}
      {isLocal() && waiting.length > 0 && (
        <div style="margin-bottom:12px" data-testid="key-request">
          <Banner level="info" title={waiting.length === 1 ? waiting[0]!.name + " is waiting for an encryption key" : waiting.length + " computers are waiting for an encryption key"}>
            A new computer you approved cannot read your profiles until you share the key from here. Open Devices, choose Share key, and type the fingerprint shown on the new computer.
            <div style="margin-top:8px">
              <a class="btn primary" href="#/devices">
                Share key…
              </a>
            </div>
          </Banner>
        </div>
      )}
      {problems.length === 0 ? (
        profiles.length === 0 ? (
          <p class="muted">
            <strong>Nothing to sync yet.</strong> Link a profile from this computer to get started.
          </p>
        ) : isLocal() || !ov.account?.sync_requested_at ? (
          <StatusLine title="Everything is in sync.">No conflicts, nothing waiting, every device checked in recently.</StatusLine>
        ) : null // the web app merges this into the "you asked your computers to sync" line below the header
      ) : (
        <section aria-labelledby="needs-attention">
          <Banner level={bad ? "bad" : "warn"} title={`${plural(problems.length, "thing")} need${problems.length === 1 ? "s" : ""} attention`}>
            Fix these first; the profile list below shows where each one comes from.
          </Banner>
          <h2 id="needs-attention" class="sr">Needs attention</h2>
          <div class="card" style="margin-top:12px">
            <ul class="problems">
              {problems.map((p) => (
                <li key={p.id}>
                  <span class={"sev " + p.level} role="img" aria-label={p.level === "bad" ? "problem" : "warning"} />
                  <div class="body">
                    <div class="t">{p.title}</div>
                    <div class="muted small">{p.detail}</div>
                  </div>
                  {p.href && (
                    <a class="btn sm" href={p.href}>
                      {p.action ?? "Open"}
                    </a>
                  )}
                </li>
              ))}
            </ul>
          </div>
        </section>
      )}

      <section class="block" aria-label="Profiles">
        {profiles.length > 4 && (
          <div class="toolbar">
            <input class="input" type="search" placeholder="Search profiles" aria-label="Search profiles" value={q} onInput={(e) => setQ((e.target as HTMLInputElement).value)} />
            <label class="row small">
              <input type="checkbox" checked={only} onChange={(e) => setOnly((e.target as HTMLInputElement).checked)} /> Only those needing attention
            </label>
          </div>
        )}
        {profiles.length === 0 ? (
          <Empty title="No profiles yet">
            <p>
              A profile appears here once a computer links one.{" "}
              {isLocal() ? (
                <>
                  Go to <a href="#/local">This computer</a>, pick a Firefox or Waterfox profile and choose "Link".
                </>
              ) : (
                <>
                  On a computer, run <code>foxsync enroll --server {location.origin}</code>, approve it under <a href="#/devices">Devices</a>, then <code>foxsync link &lt;profile&gt; --new "Name"</code>.
                </>
              )}
            </p>
          </Empty>
        ) : shown.length === 0 ? (
          <Empty title="No profile matches">
            <p>Clear the search or the filter to see all {profiles.length} profiles.</p>
          </Empty>
        ) : (
          <div class="stack">
            {shown.map(({ p, rows: r }) => (
              <ProfileCard key={p.id} p={p} rows={r} ov={ov} />
            ))}
          </div>
        )}
      </section>
    </>
  );
}

function ProgressNote({ lines }: { lines: string[] }) {
  return (
    <div class="banner info" role="status" data-testid="sync-progress" style="margin-bottom:12px">
      <Spinner label="Syncing" />
      <div>
        <div class="t">Syncing…</div>
        <div class="d small">{lines[lines.length - 1] ?? "Starting"}</div>
      </div>
    </div>
  );
}

/** Web app: ask every computer of the account to sync (they do it on their next poll, within about a minute). */
function AskToSync({ ov }: { ov: Ov }) {
  const [busy, setBusy] = useState(false);
  const devices = liveDevices(ov).length;
  return (
    <button
      class="btn primary"
      data-testid="ask-sync"
      disabled={busy || devices === 0}
      title="Each computer syncs on its next check (within about a minute while it is on)"
      onClick={async () => {
        setBusy(true);
        try {
          await remote().requestSync();
          toast("Asked your computers to sync. Watch the list below.");
          await refresh();
        } catch (e) {
          toast((e as Error).message, true);
        } finally {
          setBusy(false);
        }
      }}
    >
      {busy && <Spinner label="Asking" />} Ask my computers to sync
    </button>
  );
}

/** Which computers have synced since the last request (kept fresh while a request is open). */
function AskStatus({ ov, allClear }: { ov: Ov; allClear: boolean }) {
  const at = ov.account?.sync_requested_at ?? null;
  const devs = liveDevices(ov);
  const done = at ? devs.filter((d) => (d.last_sync_at ?? 0) >= at) : [];
  const open = !!at && done.length < devs.length && Date.now() - at < 10 * 60_000;
  useEffect(() => {
    if (!open) return;
    const t = setInterval(() => document.visibilityState === "visible" && refresh(), 4000);
    return () => clearInterval(t);
  }, [open]);
  if (!at) return null;
  const headline = `You asked your computers to sync at ${clockSec(at)}: ${done.length} of ${devs.length} have synced since`;
  const perDevice = (
    <div class="small">
      {devs.map((d) => (
        <div key={d.id}>
          <strong>{d.name}</strong>:{" "}
          {(d.last_sync_at ?? 0) >= at ? <>synced at {clockSec(d.last_sync_at)}</> : <>not yet (last synced {d.last_sync_at ? clock(d.last_sync_at) : "never"}, last seen {d.last_seen_at ? clock(d.last_seen_at) : "never"})</>}
        </div>
      ))}
      {open && <div class="muted">A computer that is off or paused syncs when it is back on.</div>}
    </div>
  );
  if (open)
    return (
      <div class="banner info" role="status" data-testid="ask-status" style="margin-bottom:12px">
        <Spinner label="Waiting" />
        <div style="width:100%">
          <div class="t">{headline}</div>
          <div class="d">{perDevice}</div>
        </div>
      </div>
    );
  // finished: one calm line (merged with "Everything is in sync" when nothing needs attention), per-computer detail behind a toggle
  return (
    <div data-testid="ask-status" style="margin-bottom:12px">
      <StatusLine title={allClear ? "Everything is in sync." : "Sync requested."} details={perDevice}>
        {headline}.
      </StatusLine>
    </div>
  );
}

const STATE_UI: Record<VState, { level: "ok" | "warn" | "bad" | "info" | "neutral"; text: string }> = {
  conflict: { level: "bad", text: "Conflicts" },
  guard: { level: "bad", text: "Opened with wrong browser" },
  pending: { level: "warn", text: "Changes waiting" },
  never: { level: "warn", text: "Not synced yet" },
  open: { level: "info", text: "Open now" },
  synced: { level: "ok", text: "In sync" },
};

/** `summary` is the label of the surrounding card; a row in the same state shows quiet text instead of a pill. */
export function VariantState({ r, summary }: { r: VRow; summary?: string }) {
  const u = STATE_UI[r.state];
  const extra: string[] = [];
  if (r.state === "pending" && r.v.in_use) extra.push("applies when the browser closes");
  const same = summary !== undefined && u.text === summary;
  return (
    <>
      {r.state !== "conflict" && (same ? <span class="muted small">{u.text}</span> : <Pill level={u.level}>{u.text}</Pill>)}
      {r.v.in_use && r.state !== "open" && <Pill level="info">Open now</Pill>}
      {r.v.conflicts > 0 && <Pill level="bad">{plural(r.v.conflicts, "conflict")}</Pill>}
      {extra.map((t) => (
        <span key={t} class="muted small">
          {t}
        </span>
      ))}
    </>
  );
}

function ProfileCard({ p, rows, ov }: { p: ProfileInfo; rows: VRow[]; ov: Ov }) {
  const h = health(rows, p);
  const fams = new Set<string>();
  rows.forEach((r) => fams.add(r.v.family));
  (["firefox", "waterfox"] as Layer[]).forEach((l) => p.layers[l]?.head && fams.add(l));
  const t = lastSync(rows);
  const total = LAYERS.reduce((n, l) => n + (p.layers[l]?.commits ?? 0), 0);
  const last = Math.max(0, ...LAYERS.map((l) => p.layers[l]?.last_commit_at ?? 0));
  const need = ov.keys?.needs.find((n) => n.profile_id === p.id);
  const head = LAYERS.map((l) => p.layers[l]).filter((l) => l?.head).sort((a, b) => (b!.last_commit_at ?? 0) - (a!.last_commit_at ?? 0))[0];
  const checked = isLocal() ? ov.checked_at : Math.max(0, ...liveDevices(ov).map((d) => d.last_seen_at ?? 0));
  return (
    <article class={"card pcard clickable" + (need ? " needkey" : "")} aria-label={p.name}>
      <header>
        <h3>
          <a class="stretch" href={`#/profile/${p.id}`} title="Open this profile">
            {p.name}
          </a>
        </h3>
        {(["firefox", "waterfox"] as const).map((f) => (
          <Chip key={f} family={f} absent={!fams.has(f)} />
        ))}
        <span class="right">
          {h.level === "ok" ? (
            <span class="okmark">
              <IconCheck /> {h.label}
            </span>
          ) : (
            <Pill level={h.level}>{h.label}</Pill>
          )}
        </span>
        <IconChevron class="chev" />
      </header>
      {need && (
        <p class="needkey-note small" role="note">
          <strong>Locked on this computer.</strong> This profile is encrypted with key <code>{need.key_id.slice(-8)}</code>, which this computer does not have, so it is skipped here. Share the key from a device that has it (Devices, Share key) or run <code>foxsync unlock --recovery-key -</code>.
        </p>
      )}
      <div class="vrows">
        {rows.length === 0 ? (
          <div class="vrow muted" style="display:block">
            No device reports this profile yet. {backend.mode === "remote" ? "Devices report after their next sync." : "Run Sync now on the profile page."}
          </div>
        ) : (
          rows.map((r) => (
            <div class="vrow" key={r.device.id + r.v.family + r.v.local_name}>
              <div>
                <Chip family={r.v.family} />
              </div>
              <div>
                <div class="dev">{r.device.name}</div>
                <div class="muted small">{r.v.local_name}</div>
              </div>
              <div class="st">
                <VariantState r={r} summary={h.label} />
                <span class="muted small">
                  synced <Time ms={r.v.last_push_at} />
                </span>
              </div>
            </div>
          ))
        )}
      </div>
      <footer>
        <span data-testid="head-line">
          {head ? (
            <>
              Last synced <strong>{clock(head.last_commit_at)}</strong>
              {head.last_commit_device ? <> by <strong>{head.last_commit_device}</strong></> : null}
            </>
          ) : (
            "Nothing synced yet"
          )}
        </span>
        <span data-testid="checked-card">{isLocal() ? "Checked" : "Last seen"} {clock(checked || null)}</span>
        <span>
          Last sync: <strong>{t ? relTime(t, ov.now) : "never"}</strong>
        </span>
        <span>
          Server: {plural(total, "version")}
          {last ? `, last change ${relTime(last, ov.now)}` : ""}
        </span>
        <span>{rows.length ? `${plural(new Set(rows.map((r) => r.device.id)).size, "device")}` : "no devices"}</span>
      </footer>
    </article>
  );
}
