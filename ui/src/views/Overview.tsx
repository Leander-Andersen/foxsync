import { useEffect, useState } from "preact/hooks";
import { DiagQuestion } from "./Diagnostics";
import type { ComponentChildren } from "preact";
import { calmLine, health, liveDevices, sortProfiles, stateInfo, variantRows, lastSync, type Problem, type SortKey, type VRow } from "../derive";
import { clock, clockSec, plural } from "../format";
import { Banner, Chip, Empty, HealthMark, IconChevron, PageHead, Pill, RefreshBar, Spinner, StatusLine, Time, useAction } from "../ui";
import { GettingStarted } from "./GettingStarted";
import { DeletedProfiles } from "./DeletedProfiles";
import { PausedBanners, isPaused } from "./Paused";
import { EnterKeyHint } from "./RecoveryKey";
import { backend, isLocal, local, refresh, remote, toast, useAsync, useOverview, useReport } from "../store";
import { SyncReportView, runSyncJob } from "../syncrun";
import { enqueueAdd, isActive, useQueue } from "../queue";
import { Dialog } from "../ui";
import { familyName } from "../format";
import { QuotaBanner } from "./Account";
import { UpdateBanner } from "./Settings";
import type { Family, Overview as Ov, ProfileInfo } from "../types";
import { FAMILIES, GECKO_FAMILIES, LAYERS, familiesOf } from "../types";

export function Overview({ problems }: { problems: Problem[] }) {
  const { data: ov, loading, updatedAt } = useOverview();
  const syncAll = useAction();
  const allReport = useReport("all");
  const [q, setQ] = useState("");
  const [only, setOnly] = useState(false);
  const [sort, setSort] = useState<SortKey>("name");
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
  const calm = calmLine(rows.map((x) => x.rows));
  const paused = isPaused(ov);
  // no "everything is in sync" while nothing moves, or while a deleted profile's folder waits for a decision here
  const quiet = paused || !!ov.notices?.length;
  // a folder here whose synced profile is deleted but restored is not linked: its card must not read "in sync"
  const unlinked = new Set((ov.notices ?? []).map((n) => n.logical_id).filter((id) => !(ov.local ?? []).some((m) => m.logical_id === id)));
  // the minute between a delete on the server and this computer noticing: not the beginner's "nothing to sync yet"
  const catchingUp = profiles.length === 0 && (ov.local ?? []).length > 0;
  const shown = sortProfiles(
    rows.filter(({ p, rows: r }) => (!q || p.name.toLowerCase().includes(q.toLowerCase())) && (!only || health(r, p).level !== "ok")),
    sort,
  );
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
        {isLocal() && <AddAll ov={ov} />}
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
      <PausedBanners ov={ov} />
      <DiagQuestion />
      {!isLocal() && <AskStatus ov={ov} allClear={!quiet && problems.length === 0 && profiles.length > 0} />}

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
        profiles.length === 0 || quiet ? null : isLocal() || !ov.account?.sync_requested_at ? (
          <StatusLine title={calm.title}>{calm.text}</StatusLine>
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
        {profiles.length >= 4 && (
          <div class="toolbar" data-testid="overview-toolbar">
            <input class="input" type="search" placeholder="Filter profiles by name" aria-label="Filter profiles by name" value={q} onInput={(e) => setQ((e.target as HTMLInputElement).value)} />
            <label class="row small">
              Sort by
              <select class="input" style="width:auto" aria-label="Sort profiles" value={sort} onChange={(e) => setSort((e.target as HTMLSelectElement).value as SortKey)} data-testid="overview-sort">
                <option value="name">Name</option>
                <option value="sync">Last sync (newest first)</option>
                <option value="status">Status (problems first)</option>
              </select>
            </label>
            <label class="row small">
              <input type="checkbox" checked={only} onChange={(e) => setOnly((e.target as HTMLInputElement).checked)} /> Only those needing attention
            </label>
          </div>
        )}
        {/* with nothing but deleted profiles the way back comes first, not the beginner's steps alone */}
        {profiles.length === 0 ? (
          <>
            <DeletedProfiles ov={ov} />
            {catchingUp ? (
              <Empty title="A synced profile of this computer was deleted">
                <p>foxsync unlinks it here by itself, within a minute. The browser profile on this computer stays as it is.</p>
              </Empty>
            ) : (
              <GettingStarted what="profiles" />
            )}
          </>
        ) : shown.length === 0 ? (
          <Empty title="No profile matches">
            <p>Clear the search or the filter to see all {profiles.length} profiles.</p>
          </Empty>
        ) : (
          <div class="stack">
            {shown.map(({ p, rows: r }) => (
              <ProfileCard key={p.id} p={p} rows={r} ov={ov} unlinked={unlinked.has(p.id)} />
            ))}
          </div>
        )}
      </section>
      {profiles.length > 0 && <DeletedProfiles ov={ov} />}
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

/** `summary` is the label of the surrounding card; a row in the same state shows quiet text instead of a pill. Every label has a tooltip that says what it means. */
export function VariantState({ r, summary }: { r: VRow; summary?: string }) {
  const u = stateInfo(r.v, r.state);
  const same = summary !== undefined && u.label === summary;
  const text: ComponentChildren =
    r.state === "synced" && r.v.last_push_at ? (
      <>
        Synced <Time ms={r.v.last_push_at} />
      </>
    ) : (
      u.label
    );
  return (
    <>
      {r.state !== "conflict" &&
        (same ? (
          <span class="muted small" title={u.tip}>
            {text}
          </span>
        ) : (
          <Pill level={u.level} title={u.tip}>
            {text}
          </Pill>
        ))}
      {r.v.in_use && r.state !== "open" && r.state !== "pending" && (
        <Pill level="info" title={stateInfo(r.v, "open").tip}>
          Browser open
        </Pill>
      )}
      {r.v.conflicts > 0 && (
        <Pill level="bad" title={stateInfo(r.v, "conflict").tip}>
          {plural(r.v.conflicts, "conflict")} to review
        </Pill>
      )}
      {r.state !== "synced" && r.v.last_push_at ? (
        <span class="muted small">
          Last upload <Time ms={r.v.last_push_at} />
        </span>
      ) : null}
    </>
  );
}

function ProfileCard({ p, rows, ov, unlinked }: { p: ProfileInfo; rows: VRow[]; ov: Ov; unlinked: boolean }) {
  const h = unlinked ? NOT_LINKED : health(rows, p);
  const fams = new Set<string>();
  rows.forEach((r) => fams.add(r.v.family));
  LAYERS.forEach((l) => l !== "common" && p.layers[l]?.head && fams.add(l));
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
        {familiesOf(p).map((f) => (
          <Chip key={f} family={f} absent={!fams.has(f)} />
        ))}
        <span class="right pstatus">
          <HealthMark h={h} at={t} />
        </span>
        <IconChevron class="chev" />
      </header>
      {need && (
        <p class="needkey-note small" role="note">
          <strong>Locked on this computer.</strong> This profile is encrypted with key <code>{need.key_id.slice(-8)}</code>, which this computer does not have, so it is skipped here. Share the key from a device that has it (Devices, Share key), or with its recovery key: <EnterKeyHint />.
        </p>
      )}
      <div class="vrows">
        {rows.length === 0 ? (
          <div class="vrow muted" style="display:block">
            {unlinked ? "The folder on this computer is not linked to it any more. Press Link again above." : <>No device reports this profile yet. {backend.mode === "remote" ? "Devices report after their next sync." : "Run Sync now on the profile page."}</>}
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
          Last sync: <strong>{t ? <Time ms={t} /> : "never"}</strong>
        </span>
        <span>
          Server: {plural(total, "version")}
          {last ? <>, last change <Time ms={last} /></> : ""}
        </span>
        <span>{rows.length ? `${plural(new Set(rows.map((r) => r.device.id)).size, "device")}` : "no devices"}</span>
      </footer>
    </article>
  );
}

const NOT_LINKED = { level: "warn" as const, label: "Not linked on this computer", tip: "This profile was deleted and restored. The folder here is not linked to it any more: press Link again above." };

/** "Add all to this computer": every synced profile missing in Firefox or Waterfox here, queued in one go (queue.ts). */
function AddAll({ ov }: { ov: Ov }) {
  const [open, setOpen] = useState(false);
  const lp = useAsync(() => local().localProfiles(), [ov.local?.length]);
  const queue = useQueue();
  if (!lp.data) return null;
  // browsers that have a profile folder here; both when none is found (the setup walkthrough does the same)
  const fams = FAMILIES.filter((f) => lp.data!.some((x) => x.family === f));
  const want = fams.length ? fams : GECKO_FAMILIES;
  const linked = new Set((ov.local ?? []).map((m) => m.logical_id + "/" + m.family));
  const pending = new Set(queue.filter(isActive).map((i) => i.logicalId + "/" + i.family));
  const missing: { key: string; p: ProfileInfo; family: Family }[] = [];
  for (const p of ov.profiles.filter((x) => !x.deleted_at))
    for (const f of want.filter((w) => familiesOf(p).includes(w))) if (!linked.has(p.id + "/" + f) && !pending.has(p.id + "/" + f)) missing.push({ key: p.id + "/" + f, p, family: f });
  if (missing.length === 0) return null;
  return (
    <>
      <button class="btn" data-testid="add-all" onClick={() => setOpen(true)}>
        Add all to this computer…
      </button>
      {open && <AddAllDialog missing={missing} onClose={() => setOpen(false)} />}
    </>
  );
}

function AddAllDialog({ missing, onClose }: { missing: { key: string; p: ProfileInfo; family: Family }[]; onClose: () => void }) {
  const [on, setOn] = useState<Record<string, boolean>>(() => Object.fromEntries(missing.map((m) => [m.key, true])));
  const chosen = missing.filter((m) => on[m.key]);
  const run = () => {
    for (const m of chosen) enqueueAdd(m.p.id, m.p.name, m.family);
    onClose();
  };
  return (
    <Dialog
      title="Add synced profiles to this computer"
      onClose={onClose}
      footer={
        <>
          <button class="btn" onClick={onClose}>
            Cancel
          </button>
          <button class="btn primary" data-testid="add-all-confirm" disabled={chosen.length === 0} onClick={run}>
            Add {plural(chosen.length, "profile")}
          </button>
        </>
      }
    >
      <div class="stack">
        <p class="small">
          Each ticked pair becomes a new browser profile that is linked to the synced profile and filled from the server. They are added one after another in the background. A browser that is running may need a restart to show the new profile.
        </p>
        <ul class="plain" style="list-style:none;margin:0;padding:0">
          {missing.map((m) => (
            <li key={m.key}>
              <label class="row">
                <input type="checkbox" checked={!!on[m.key]} onChange={(e) => setOn({ ...on, [m.key]: (e.target as HTMLInputElement).checked })} /> {m.p.name} <span class="muted">in {familyName(m.family)}</span>
              </label>
            </li>
          ))}
        </ul>
      </div>
    </Dialog>
  );
}
