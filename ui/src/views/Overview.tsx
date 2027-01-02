import { useEffect, useState } from "preact/hooks";
import { DiagQuestion } from "./Diagnostics";
import type { ComponentChildren } from "preact";
import { awayNote, calmLine, cardStates, health, liveDevices, sortProfiles, staleDays, stateInfo, variantRows, lastSync, type Health, type Problem, type SortKey, type VRow } from "../derive";
import { clock, clockSec, plural } from "../format";
import { quotaBytes } from "../errors";
import { Banner, Chip, Empty, IconInfo, IconCheck, IconChevron, IconWarn, PageHead, Pill, RefreshBar, Spinner, StatusLine, Time, useAction } from "../ui";
import { GettingStarted } from "./GettingStarted";
import { BackgroundBanner, notSyncing, useBackground } from "./Background";
import { SignInQuestion } from "./SignIn";
import { DeletedProfiles } from "./DeletedProfiles";
import { HealthLine, useHealth, ComputerPill } from "./health";
import { computerState } from "../health";
import { PausedBanners, accountPaused, isPaused } from "./Paused";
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

export function Overview({ problems: all }: { problems: Problem[] }) {
  const { data: ov, loading, updatedAt } = useOverview();
  const syncAll = useAction();
  const allReport = useReport("all");
  const [q, setQ] = useState("");
  const [only, setOnly] = useState(false);
  const [sort, setSort] = useState<SortKey>("name");
  const cards = useOpenCards();
  // devices of the account the server lists as waiting for a key; only this computer can be asked to share (local mode)
  const awaiting = useAsync(async () => (isLocal() ? local().awaiting() : []), []);
  useEffect(() => {
    if (!isLocal()) return;
    const t = setInterval(() => document.visibilityState === "visible" && awaiting.reload(), 15_000);
    return () => clearInterval(t);
  }, []);
  const background = useBackground(isLocal());
  const health = useHealth(isLocal());
  if (!ov) return null;
  const profiles = ov.profiles.filter((p) => !p.deleted_at);
  const waiting = awaiting.data ?? [];
  // the banner about a computer waiting for the key says it once: not the same again in the list below
  const problems = all.filter((p) => !waiting.some((w) => p.id === "k:" + w.id));
  const stopped = notSyncing(background.data) ? background.data! : null;
  // a folder here whose synced profile is deleted but restored is not linked: its card must not read "in sync"
  const unlinked = new Set((ov.notices ?? []).map((n) => n.logical_id).filter((id) => !(ov.local ?? []).some((m) => m.logical_id === id)));
  const pause = ov.paused ? "here" : accountPaused(ov) ? "account" : null;
  const rows = profiles.map((p) => {
    const r = variantRows(ov, p.id);
    const locked = !!ov.keys?.needs.some((n) => n.profile_id === p.id);
    const states = cardStates(r, p, { locked, unlinked: unlinked.has(p.id), paused: pause, now: ov.now });
    return { p, rows: r, states, level: states[0]!.level };
  });
  // the website has no status of a computer to say that the storage is used up (the local app has QuotaBanner)
  const usage = isLocal() ? undefined : ov.account?.usage;
  const full = usage && usage.storage_bytes_limit > 0 && usage.storage_bytes_used >= usage.storage_bytes_limit * 0.95 ? usage : null;
  const calm = calmLine(rows.map((x) => x.level));
  const nobody = profiles.length > 0 && liveDevices(ov).length === 0;
  const paused = isPaused(ov);
  // no "everything is in sync" while nothing moves, or while a deleted profile's folder waits for a decision here
  const quiet = paused || !!full || !!ov.notices?.length || !!stopped || (isLocal() && (!!health.error || (!!health.data && health.data.level !== "ok")));
  // the minute between a delete on the server and this computer noticing: not the beginner's "nothing to sync yet"
  const catchingUp = profiles.length === 0 && (ov.local ?? []).length > 0;
  const needle = q.trim().toLowerCase();
  const matches = (p: ProfileInfo, r: VRow[]) => !needle || p.name.toLowerCase().includes(needle) || r.some((x) => x.device.name.toLowerCase().includes(needle));
  const shown = sortProfiles(
    rows.filter(({ p, rows: r, level }) => matches(p, r) && (!only || level !== "ok")),
    sort,
  );
  const allOpen = shown.length > 0 && shown.every(({ p }) => cards.isOpen(p.id));
  return (
    <>
      <PageHead title="Profiles" sub="Your profiles, the browsers they run in, and whether they are in sync.">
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
      {/* when all is well this is said on the health line below, not on a line of its own */}
      {isLocal() && !!ov.last_sync_at && health.data?.level !== "ok" && (
        <p class="muted small" data-testid="checked-line" style="margin:-6px 0 12px">
          This computer last synced <strong>{clock(ov.last_sync_at)}</strong>.
        </p>
      )}
      {isLocal() && syncAll.busy && <ProgressNote lines={syncAll.progress} />}
      {isLocal() && allReport && !syncAll.busy && (
        <div style="margin-bottom:12px">
          <SyncReportView r={allReport} title="Sync all" />
        </div>
      )}
      {stopped && <BackgroundBanner status={stopped} reload={background.reload} />}
      <SignInQuestion status={background.data} reload={background.reload} />
      {isLocal() && (
        <HealthLine
          health={health}
          hide={["paused", "profile_conflict", ...(stopped ? ["sync_stopped"] : [])]}
          tail={
            !!ov.last_sync_at && (
              <span class="muted" data-testid="checked-line">
                This computer last synced <strong>{clock(ov.last_sync_at)}</strong>.
              </span>
            )
          }
        />
      )}
      <PausedBanners ov={ov} />
      {full && (
        <div style="margin-bottom:12px" data-testid="storage-full">
          <Banner level="warn" title={full.storage_bytes_used >= full.storage_bytes_limit ? "Storage is full" : "Storage is almost full"}>
            {quotaBytes(full.storage_bytes_used)} of {quotaBytes(full.storage_bytes_limit)} used. Delete profiles you no longer need and choose Delete now in the list of deleted profiles, or ask your administrator for more.
            <div style="margin-top:8px">
              <a class="btn" href="#/account">
                See usage
              </a>
            </div>
          </Banner>
        </div>
      )}
      {!isLocal() && <AskStatus ov={ov} allClear={!quiet && !nobody && problems.length === 0 && rows.length > 0 && rows.every((x) => x.level === "ok")} />}

      {isLocal() && <UpdateBanner />}
      {isLocal() && <QuotaBanner />}
      {isLocal() && waiting.length > 0 && (
        <div style="margin-bottom:12px" data-testid="key-request">
          <Banner level="info" title={waiting.length === 1 ? waiting[0]!.name + " is waiting for an encryption key" : waiting.length + " computers are waiting for an encryption key"}>
            A new computer you approved cannot read your profiles until you share the key from here. Open Computers, choose Share key, and type the fingerprint shown on the new computer.
            <div style="margin-top:8px">
              <a class="btn primary" href="#/devices">
                Share key…
              </a>
            </div>
          </Banner>
        </div>
      )}
      {nobody && (
        <div style="margin-bottom:12px" data-testid="no-computers">
          <Banner level="warn" title="No computer syncs these profiles.">
            Connect one to use them again.
            <div style="margin-top:8px">
              <a class="btn primary" href="#/devices">
                Connect a computer
              </a>
            </div>
          </Banner>
        </div>
      )}
      {problems.length === 0 ? (
        profiles.length === 0 || quiet || nobody ? null : isLocal() || !ov.account?.sync_requested_at || rows.some((x) => x.level !== "ok") ? (
          <StatusLine title={calm.title}>{calm.text}</StatusLine>
        ) : null // the web app merges this into the "you asked your computers to sync" line below the header
      ) : (
        <section aria-labelledby="needs-attention">
          <h2 id="needs-attention">{plural(problems.length, "thing")} need{problems.length === 1 ? "s" : ""} attention</h2>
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
        {profiles.length >= 2 && (
          <div class="toolbar" data-testid="overview-toolbar">
            {profiles.length >= 4 && (
              <>
                <input class="input" type="search" placeholder="Search profiles or computers" aria-label="Search profiles or computers" value={q} onInput={(e) => setQ((e.target as HTMLInputElement).value)} />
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
              </>
            )}
            <button
              class="btn right"
              data-testid="toggle-all"
              disabled={shown.length === 0}
              onClick={() =>
                cards.set(
                  shown.map(({ p }) => p.id),
                  !allOpen,
                  profiles.map((x) => x.id),
                )
              }
            >
              {allOpen ? "Close all" : "Open all"}
            </button>
          </div>
        )}
        {/* with nothing but deleted profiles the way back comes first, not the beginner's steps alone */}
        {profiles.length === 0 ? (
          <>
            <DeletedProfiles ov={ov} alone />
            {catchingUp ? (
              <Empty title="A synced profile of this computer was deleted">
                <p>foxsync stops syncing it here by itself, within a minute. The browser profile on this computer stays as it is.</p>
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
            {shown.map(({ p, rows: r, states }) => (
              <ProfileCard
                key={p.id}
                p={p}
                rows={r}
                states={states}
                ov={ov}
                unlinked={unlinked.has(p.id)}
                open={cards.isOpen(p.id)}
                toggle={() =>
                  cards.set(
                    [p.id],
                    !cards.isOpen(p.id),
                    profiles.map((x) => x.id),
                  )
                }
              />
            ))}
          </div>
        )}
      </section>
      {profiles.length > 0 && <DeletedProfiles ov={ov} />}
      <DiagQuestion />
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
  const now = useOverview().data?.now ?? Date.now();
  const known = computerState(r.device, now);
  // up to date as far as the data goes, but the computer itself is not known to work: its state is said instead of green
  const u = r.state === "synced" && known.kind !== "ok" && known.kind !== "server" ? { ...stateInfo(r.v, r.state), level: "neutral" as const } : stateInfo(r.v, r.state);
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
      {known.kind !== "ok" && known.kind !== "server" && <ComputerPill d={r.device} now={now} />}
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

const CARDS_KEY = "foxsync.cards";
const CARDS_MAX = 200;

function readOpenCards(): string[] {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(CARDS_KEY) ?? "{}");
    return v && typeof v === "object" ? Object.keys(v).slice(0, CARDS_MAX) : [];
  } catch {
    return []; // storage blocked or not ours: every card starts closed
  }
}

/** Which profile cards are open, remembered per browser. Ids of profiles that are gone are dropped on the next change. */
function useOpenCards() {
  const [open, setOpen] = useState(() => new Set(readOpenCards()));
  return {
    isOpen: (id: string) => open.has(id),
    set(ids: string[], on: boolean, live: string[]) {
      const next = new Set(open);
      for (const id of ids) on ? next.add(id) : next.delete(id);
      const keep = [...next].filter((id) => live.includes(id)).slice(-CARDS_MAX);
      setOpen(new Set(keep));
      try {
        localStorage.setItem(CARDS_KEY, JSON.stringify(Object.fromEntries(keep.map((id) => [id, 1]))));
      } catch {
        // storage blocked: the cards still work, they are just not remembered
      }
    },
  };
}

/** A state in words with a sign; colour only supports it. */
function CardState({ h }: { h: Health }) {
  if (h.level === "ok")
    return (
      <span class="okmark" title={h.tip}>
        <IconCheck /> {h.label}
      </span>
    );
  return (
    <span class={"pflag " + h.level} title={h.tip}>
      {h.level === "info" ? <IconInfo /> : <IconWarn />} {h.label}
    </span>
  );
}

function ProfileCard({ p, rows, states, ov, unlinked, open, toggle }: { p: ProfileInfo; rows: VRow[]; states: Health[]; ov: Ov; unlinked: boolean; open: boolean; toggle: () => void }) {
  // the rows below show quiet text instead of a pill when they are in the profile's own state
  const summary = unlinked ? undefined : health(rows, p).label;
  const fams = new Set<string>();
  rows.forEach((r) => fams.add(r.v.family));
  LAYERS.forEach((l) => l !== "common" && l !== "mapped" && p.layers[l]?.head && fams.add(l));
  const t = lastSync(rows);
  const total = LAYERS.reduce((n, l) => n + (p.layers[l]?.commits ?? 0), 0);
  const last = Math.max(0, ...LAYERS.map((l) => p.layers[l]?.last_commit_at ?? 0));
  const need = ov.keys?.needs.find((n) => n.profile_id === p.id);
  const head = LAYERS.map((l) => p.layers[l]).filter((l) => l?.head).sort((a, b) => (b!.last_commit_at ?? 0) - (a!.last_commit_at ?? 0))[0];
  const checked = isLocal() ? ov.checked_at : Math.max(0, ...liveDevices(ov).map((d) => d.last_seen_at ?? 0));
  const computers = new Set(rows.map((r) => r.device.id)).size;
  const body = "pbody-" + p.id;
  const away = awayNote(rows);
  return (
    <article class={"card pcard" + (open ? " open" : "") + (need ? " needkey" : "")} aria-label={p.name}>
      <header
        class="pline"
        onClick={(e) => {
          // the free space of the line opens and closes; its link and button do their own thing
          if (!(e.target as Element).closest("a, button")) toggle();
        }}
      >
        <button class="ptoggle" aria-expanded={open} aria-controls={body} aria-label={`Computers of ${p.name}`} onClick={toggle}>
          <IconChevron />
        </button>
        <h3>
          <a href={`#/profile/${p.id}`} title="Open this profile">
            {p.name}
          </a>
        </h3>
        <span class="pstatus">
          {states.map((h) => (
            <CardState key={h.label} h={h} />
          ))}
          {away && <span class={"paway muted" + (states[0]!.level === "ok" ? "" : " below")}>{away}</span>}
        </span>
        <span class="pmeta">
          <span class="pfams">
            {familiesOf(p)
              .filter((f) => fams.size === 0 || fams.has(f))
              .map((f) => (
                <Chip key={f} family={f} absent={!fams.has(f)} />
              ))}
          </span>
          <span class="pcount">{computers ? plural(computers, "computer") : "No computers"}</span>
          <span class="ptime">{t ? <Time ms={t} /> : "never synced"}</span>
        </span>
      </header>
      <div id={body} hidden={!open}>
        {need && (
          <p class="needkey-note small" role="note">
            <strong>Locked on this computer.</strong> This profile is encrypted with key <code>{need.key_id.slice(-8)}</code>, which this computer does not have, so it is skipped here. Share the key from a computer that has it (Computers, Share key), or with its recovery key: <EnterKeyHint />.
          </p>
        )}
        <div class="vrows">
          {rows.length === 0 ? (
            <div class="vrow muted" style="display:block">
              {unlinked ? "The folder on this computer is not synced with it any more. Press Sync again above." : <>No computer syncs this profile yet. {backend.mode === "remote" ? "A computer shows here after its next sync." : "Press Sync now on the profile page."}</>}
            </div>
          ) : (
            rows.map((r) => {
              const days = staleDays(r.device);
              return (
                <div class="vrow" key={r.device.id + r.v.family + r.v.local_name}>
                  <div>
                    <Chip family={r.v.family} />
                  </div>
                  <div>
                    <div class="dev">{r.device.name}</div>
                    <div class="muted small">{r.v.local_name}</div>
                  </div>
                  <div class="st">
                    {days !== null && <Pill level="warn">Not seen for {days} days</Pill>}
                    <VariantState r={r} summary={summary} />
                  </div>
                </div>
              );
            })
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
            Server: {plural(total, "version")}
            {last ? <>, last change <Time ms={last} /></> : ""}
          </span>
          <a class="btn sm right" href={`#/profile/${p.id}`}>
            Open profile
          </a>
        </footer>
      </div>
    </article>
  );
}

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
          Each ticked pair becomes a new browser profile that is synced and filled from the server. They are added one after another in the background. A browser that is running may need a restart to show the new profile.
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
