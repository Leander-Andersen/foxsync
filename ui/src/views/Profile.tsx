import { Fragment } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";
import { variantRows, health, lastSync, type VRow } from "../derive";
import { bytes, clock, familyName, plural, shortId, OPEN_APP } from "../format";
import { cutText } from "../cut";
import { backend, go, isLocal, local, refresh, remote, toast, useAsync, useOverview, useReport, useRoute } from "../store";
import type { BookmarkNode, Family, JobState, Layer, LayerContent, LocalMapping, ProfileInfo } from "../types";
import { LAYERS, familiesOf } from "../types";
import {
  Banner,
  Chip,
  ConfirmDialog,
  Dialog,
  Empty,
  ErrorBox,
  HealthMark,
  Loading,
  PageHead,
  Pill,
  ProgressLines,
  RefreshBar,
  Spinner,
  Time,
  useAction,
} from "../ui";
import { VariantState } from "./Overview";
import { HoldDialog } from "./HoldDialog";
import { Versions } from "./Versions";
import { isActive, useQueue, useQueueFinished } from "../queue";
import { undoDelete } from "./DeletedProfiles";
import { EnterKeyHint } from "./RecoveryKey";
import { AddToBrowserDialog, CopyDialog, LinkExistingDialog, UnlinkDialog } from "./Manage";
import { SyncReportView, runSyncJob } from "../syncrun";

export function Profile({ id }: { id: string }) {
  const { data: ov, loading, updatedAt } = useOverview();
  const [dlg, setDlg] = useState<null | "rename" | "delete">(null);
  const [inspect, setInspect] = useState<{ layer: Layer; snapshot?: string } | null>(null);
  const [technical, setTechnical] = useState(false);
  // "Look inside" shows it further down: take the reader there
  const look = (layer: Layer, snapshot: string) => {
    setTechnical(true);
    setInspect({ layer, snapshot });
    setTimeout(() => document.getElementById("contents")?.scrollIntoView(), 100);
  };
  const p = ov?.profiles.find((x) => x.id === id && !x.deleted_at);
  const gone = ov?.profiles.find((x) => x.id === id && x.deleted_at);
  // "#/profile/<id>?delete=1&from=<computer>": the local app sent the owner here to confirm a delete (DESIGN section 24).
  // The dialog opens ready, but nothing is deleted before the typed name and the explicit click.
  const route = useRoute();
  const askedBy = route.query.get("delete") === "1" ? cutText(route.query.get("from") ?? "", 80) || "a computer of yours" : null;
  const askedFor = useRef("");
  useEffect(() => {
    const key = askedBy === null ? "" : route.path + "?" + route.query.toString();
    if (key !== askedFor.current && p && backend.canAdmin) {
      askedFor.current = key;
      if (key) setDlg("delete"); // a new request (also when the address changes in an open tab)
    }
  }, [askedBy, route.query.toString(), !!p]);
  if (!ov) return null;
  if (gone && !p)
    return (
      <Empty title={`"${gone.name}" was deleted`}>
        <p data-testid="deleted-state">
          Deleted <Time ms={gone.deleted_at} exact />. It no longer syncs on any computer. The server keeps its data for 30 days{backend.canAdmin ? ", so you can undo this until then" : ""}; then it is removed for good (the day is shown with the deleted profiles on the <a href="#/">Profiles</a> page). Computers that had it stopped syncing their copy and kept it.
        </p>
        {backend.canAdmin && (
          <p>
            <button class="btn primary" data-testid="undo-delete" onClick={() => void undoDelete(gone.id, gone.name)}>
              Undo delete
            </button>{" "}
            <a href="#/">Back to all profiles</a>
          </p>
        )}
      </Empty>
    );
  if (!p)
    return (
      <>
        <PageHead title="Profile not found" crumbs={[{ label: "Profiles", href: "#/" }, { label: "Profile not found" }]} />
        <Empty title="No such profile">
          <p>
            It may have been deleted, or this link is from another account. <a href="#/">Back to all profiles</a>.
          </p>
        </Empty>
      </>
    );
  const rows = variantRows(ov, p.id);
  const computers = new Set(rows.map((r) => r.device.id)).size;
  const need = ov.keys?.needs.find((n) => n.profile_id === p.id);
  const notLinked = !!ov.notices?.some((n) => n.logical_id === p.id) && !(ov.local ?? []).some((m) => m.logical_id === p.id);
  const h = notLinked ? { level: "warn" as const, label: "Not synced on this computer", tip: "This profile was deleted and restored. Press Sync again above." } : health(rows, p);
  return (
    <>
      <PageHead title={p.name} crumbs={[{ label: "Profiles", href: "#/" }, { label: p.name }]} sub={computers === 0 ? "No computer syncs this profile." : `This profile is synced on ${plural(computers, "computer")}.`}>
        <HealthMark h={h} at={lastSync(rows)} />
        <RefreshBar onRefresh={() => refresh()} loading={loading} updatedAt={updatedAt} />
        <button class="btn" onClick={() => setDlg("rename")}>
          Rename
        </button>
        {backend.canAdmin && (
          <button class="btn danger" onClick={() => setDlg("delete")}>
            Delete…
          </button>
        )}
      </PageHead>
      {dlg === "rename" && <RenameDialog p={p} onClose={() => setDlg(null)} />}
      {dlg === "delete" && (
        <HoldDialog
          title={`Delete "${p.name}"?`}
          label="Delete profile"
          onClose={() => {
            setDlg(null);
            if (askedBy !== null) go(`/profile/${p.id}`); // drop the ?delete=1 request from the address
          }}
          onConfirm={async () => {
            await remote().deleteProfile(p.id);
            await refresh();
            toast(`"${p.name}" was deleted. You can bring it back from the overview for 30 days.`, false, true, { label: "Undo", run: () => void undoDelete(p.id, p.name) });
            go(`/profile/${p.id}`);
          }}
        >
          {askedBy !== null && (
            <Banner level="info" title={`Requested from ${askedBy}`}>
              You deleted this profile's local copy there and asked to delete the synced copy too. Nothing is deleted until you confirm here.
            </Banner>
          )}
          <p>
            It stops syncing on all your computers. The browser profiles on your computers are not touched. You can bring it back for 30 days.
          </p>
        </HoldDialog>
      )}

      {need && (
        <Banner level="warn" title="This computer does not have this profile's encryption key">
          The profile is encrypted with key <code>{need.key_id.slice(-8)}</code>. Syncing, restoring and reading it are skipped here until a computer that has the key shares it (Computers, Share key), or with its recovery key: <EnterKeyHint />.
        </Banner>
      )}
      {isLocal() && !need && <LocalActions p={p} />}
      <VariantsPanel rows={rows} summary={h.label} />
      <Versions p={p} onLook={look} />
      <details class="block technical" open={technical} onToggle={(e) => setTechnical((e.target as HTMLDetailsElement).open)} data-testid="technical">
        <summary>Technical details</summary>
        <p class="small muted">
          Created {clock(p.created_at)}. Id <code class="wrapany">{p.id}</code>
        </p>
        {technical && (
          <>
            <LayersPanel p={p} />
            {isLocal() ? need ? null : <Inspector p={p} target={inspect} onClear={() => setInspect(null)} /> : <RemoteContentNote />}
          </>
        )}
      </details>
    </>
  );
}

function RenameDialog({ p, onClose }: { p: ProfileInfo; onClose: () => void }) {
  const [name, setName] = useState(p.name);
  const a = useAction();
  const valid = name.trim().length > 0 && name.trim().length <= 100;
  const save = async () => {
    const ok = await a.run(async () => {
      await backend.rename(p.id, name.trim());
      await refresh();
      return true;
    });
    if (ok) {
      toast("Renamed to " + name.trim());
      onClose();
    }
  };
  return (
    <Dialog
      title="Rename profile"
      onClose={onClose}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            Cancel
          </button>
          <button class="btn primary" onClick={save} disabled={!valid || a.busy || name.trim() === p.name}>
            {a.busy && <Spinner />} Save
          </button>
        </>
      }
    >
      <label class="field">
        Name
        <input class="input" value={name} maxLength={100} onInput={(e) => setName((e.target as HTMLInputElement).value)} onKeyDown={(e) => e.key === "Enter" && valid && save()} />
        <div class="hint">The name of this profile on all your computers. The names in the browsers do not change.</div>
      </label>
      {a.error && <ErrorBox error={a.error} />}
    </Dialog>
  );
}

// ---------- local actions ----------
function LocalActions({ p }: { p: ProfileInfo }) {
  const qdone = useQueueFinished();
  const maps = useAsync(() => local().localOverviewExtras(), [p.id, qdone]);
  const mine: LocalMapping[] = (maps.data?.local ?? []).filter((m) => m.logical_id === p.id);
  const [open, setOpen] = useState<null | Family>(null);
  const [add, setAdd] = useState<null | Family>(null);
  const [copy, setCopy] = useState(false);
  const [linkEx, setLinkEx] = useState(false);
  const [unlink, setUnlink] = useState<LocalMapping | null>(null);
  const [useLoc, setUseLoc] = useState<LocalMapping | null>(null);
  const [pushLook, setPushLook] = useState<LocalMapping | null>(null);
  const queue = useQueue();
  const queued = (f: Family) => queue.find((i) => i.logicalId === p.id && i.family === f && isActive(i)) ?? null;
  const sync = useAction();
  const report = useReport(p.id);
  // only browsers that were found on this computer are offered
  const roots = useAsync(() => local().profileRoots(), []);
  const here = familiesOf(p).filter((f) => !!roots.data?.[f]?.length);
  const runSync = async () => {
    const r = await sync.run((onP) => runSyncJob(p.id, "profiles/" + p.id + "/sync", { action: "sync" }, (j: JobState) => onP(j.progress)));
    if (r) toast(r.ok ? "Sync finished" : "Sync did not finish cleanly", !r.ok);
  };
  return (
    <section class="block" aria-label="This computer">
      <header>
        <h2>On this computer</h2>
        <span class="sub">{mine.length ? plural(mine.length, "browser profile") + " synced" : "No browser profile here syncs with this yet"}</span>
      </header>
      <div class="card pad stack">
        <div class="actionrow">
          <button class="btn primary" data-testid="sync-now" onClick={runSync} disabled={sync.busy || mine.length === 0}>
            {sync.busy && <Spinner label="Syncing" />} Sync now
          </button>
          {familiesOf(p).map((f) => {
            const has = mine.find((m) => m.family === f);
            if (!has && !queued(f) && !here.includes(f)) return null;
            return has ? (
              <button key={f} class="btn" onClick={() => setOpen(f)} aria-label={`Open in ${familyName(f)}`}>
                Open in {familyName(f)}
              </button>
            ) : queued(f) ? (
              <button key={f} class="btn" data-testid={"add-" + f} disabled>
                {queued(f)!.state === "working" ? `Adding to ${familyName(f)}…` : `Queued for ${familyName(f)}`}
              </button>
            ) : (
              <button key={f} class="btn" data-testid={"add-" + f} onClick={() => setAdd(f)} title="Creates a synced profile in this browser, with the shared settings">
                Add to {familyName(f)}
              </button>
            );
          })}
        </div>
        <div class="actionrow minor">
          <span class="lead">Less common:</span>
          {here.length > 0 && (
          <button class="btn sm ghost" data-testid="copy-profile" onClick={() => setCopy(true)} title="A one-time copy that is not synced">
            Copy into a new profile…
          </button>
          )}
          <button class="btn sm ghost" data-testid="link-existing" onClick={() => setLinkEx(true)}>
            Sync a profile of this computer…
          </button>
        </div>
        {mine.length > 0 && (
          <div class="mapped">
            {mine.map((m) => (
              <Fragment key={m.path}>
                <Chip family={m.family} />
                <span>
                  {m.local_name}{" "}
                  {m.in_use ? <Pill level="info">Open now</Pill> : <span class="st">Closed</span>}{" "}
                  {m.guard?.flagged && <Pill level="bad">Opened with wrong browser</Pill>}
                </span>
                <span class="row">
                  <button class="btn sm ghost" data-testid="push-look" onClick={() => setPushLook(m)} title="Make this copy's icon and theme the look of this profile on every computer">
                    Use this computer's look everywhere…
                  </button>
                  <button class="btn sm ghost" data-testid="use-local" onClick={() => setUseLoc(m)} title="Every other computer gets what this computer has">
                    Replace all others with this computer's copy…
                  </button>
                  <button class="btn sm ghost" data-testid="unlink" onClick={() => setUnlink(m)} title="Stop syncing this browser profile with this synced profile">
                    Stop syncing here…
                  </button>
                </span>
              </Fragment>
            ))}
          </div>
        )}
        {maps.error && <ErrorBox error={maps.error} retry={maps.reload} />}
        {sync.busy && (
          <div class="banner info" role="status" data-testid="sync-progress">
            <Spinner label="Syncing" />
            <div>
              <div class="t">Syncing…</div>
              <div class="d small">{sync.progress[sync.progress.length - 1] ?? "Starting"}</div>
            </div>
          </div>
        )}
        {sync.error && <ErrorBox error={sync.error} what="Sync did not finish" />}
        {report && !sync.busy && <SyncReportView r={report} />}
      </div>
      {open && <OpenDialog p={p} family={open} exists={!!mine.find((m) => m.family === open)} onClose={() => (setOpen(null), maps.reload())} />}
      {add && <AddToBrowserDialog p={p} family={add} onClose={() => (setAdd(null), maps.reload())} />}
      {copy && <CopyDialog p={p} browsers={here} onClose={() => setCopy(false)} />}
      {linkEx && <LinkExistingDialog p={p} onClose={() => (setLinkEx(false), maps.reload())} />}
      {pushLook && (
        <ConfirmDialog
          title="Use this computer's look everywhere"
          confirmLabel="Use it everywhere"
          onClose={() => setPushLook(null)}
          onConfirm={async () => {
            const r = await local().pushLook(p.id, pushLook.family);
            await refresh();
            toast(r.already ? "All your computers already have this look" : `Every computer gets this look of ${p.name} on its next sync.`);
          }}
        >
          <p>
            The icon, the picker colours and the theme of the {familyName(pushLook.family)} profile <strong>{pushLook.local_name}</strong> become the look of <strong>{p.name}</strong> on every computer, even if another computer changed its look meanwhile.
          </p>
          <ul class="small">
            <li>Nothing else is changed. The look that is replaced stays in the history.</li>
            <li>Without this, a look that only this computer changed travels on its own; use this to settle a disagreement in your favour.</li>
          </ul>
        </ConfirmDialog>
      )}
      {useLoc && (
        <HoldDialog
          title="Replace all others with this computer's copy?"
          label="Replace them"
          onClose={() => setUseLoc(null)}
          onConfirm={async () => {
            await local().job("use-local", { profile: useLoc.path });
            await refresh();
            toast(`All your computers get this computer's copy of ${p.name}.`);
          }}
        >
          <p>
            Every computer gets <strong>{p.name}</strong> as the {familyName(useLoc.family)} profile <strong>{useLoc.local_name}</strong> has it here.
          </p>
          <ul class="small">
            <li>What other computers changed since this one last synced is not merged in. It stays in the earlier versions, so you can bring it back.</li>
            <li>A computer gets it when its browser is closed, and saves a backup of what it replaces.</li>
          </ul>
        </HoldDialog>
      )}
      {unlink && <UnlinkDialog path={unlink.path} name={unlink.local_name} logical={p.name} onClose={() => setUnlink(null)} onDone={maps.reload} />}
    </section>
  );
}

function OpenDialog({ p, family, exists, onClose }: { p: ProfileInfo; family: Family; exists: boolean; onClose: () => void }) {
  const a = useAction();
  const [done, setDone] = useState<any>(null);
  const other = family === "firefox" ? "Waterfox" : family === "waterfox" ? "Firefox" : "other";
  const run = async () => {
    const r = await a.run((onP) => local().job("open", { logical_id: p.id, family }, (j: JobState) => onP(j.progress)));
    if (r) {
      setDone(r);
      refresh();
    }
  };
  return (
    <Dialog
      title={`Open "${p.name}" in ${familyName(family)}`}
      onClose={onClose}
      footer={
        done ? (
          <button class="btn primary" onClick={onClose}>
            Done
          </button>
        ) : (
          <>
            <button class="btn" onClick={onClose} disabled={a.busy}>
              Cancel
            </button>
            <button class="btn primary" onClick={run} disabled={a.busy}>
              {a.busy && <Spinner />} {exists ? "Open" : "Create and open"}
            </button>
          </>
        )
      }
    >
      <div class="stack">
        {!exists && (
          <>
            <p>
              This creates a new {familyName(family)} profile named "{p.name}" next to your {other} one, fills it from the shared settings, and syncs both so they stay together.
            </p>
            <div class="grid cols-2">
              <div class="card pad">
                <h3>Shared by both browsers</h3>
                <p class="small muted">Bookmarks, most settings, user.js, userChrome.css, containers, and add-ons that work in both browsers.</p>
              </div>
              <div class="card pad">
                <h3>Stays with each browser</h3>
                <p class="small muted">History, search engines, window layout, {familyName(family)}-only or {other}-only settings and add-ons.</p>
              </div>
            </div>
          </>
        )}
        {exists && <p>foxsync first brings the profile up to date, then starts {familyName(family)}.</p>}
        <ProgressLines lines={a.progress} />
        {a.error && <ErrorBox error={a.error} what={a.error.message.toLowerCase().includes("not found") || a.error.message.includes("no ") ? "Could not start the browser" : "Could not open"} />}
        {done && (
          <Banner level={done.in_use ? "info" : "ok"} title={done.in_use ? `${familyName(family)} already has this profile open` : `${familyName(family)} was started`}>
            {done.created ? "The synced profile was created. " : ""}
            {done.sync_note ?? ""}
            {(done.warnings ?? []).join(" ")}
          </Banner>
        )}
      </div>
    </Dialog>
  );
}

// ---------- layers ----------
function LayersPanel({ p }: { p: ProfileInfo }) {
  const what: Record<Layer, string> = {
    common: "Shared by the browsers of this profile",
    firefox: "Firefox only",
    waterfox: "Waterfox only",
    chromium: "Chromium only",
    chrome: "Chrome only",
    brave: "Brave only",
    vivaldi: "Vivaldi only",
    opera: "Opera only",
    operagx: "Opera GX only",
    edge: "Edge only",
    mapped: "Settings that some browsers share under a name of their own",
  };
  return (
    <section class="block" aria-label="Parts">
      <header>
        <h2>Parts</h2>
        <span class="sub">Each part has its own versions. A browser profile is the shared part plus its own.</span>
      </header>
      <div class="card scroll-x">
        <table class="t layers stackable">
          <thead>
            <tr>
              <th>Part</th>
              <th>Version</th>
              <th>Last change</th>
              <th>Size</th>
              <th title="Versions kept on the server">Kept</th>
            </tr>
          </thead>
          <tbody>
            {LAYERS.filter((l) => p.layers[l]?.head).map((l) => {
              const li = p.layers[l]!;
              return (
                <tr key={l}>
                  <td data-label="Part">
                    <div class="layer-name">
                      <Chip family={l} />
                      <span class="muted">{what[l]}</span>
                    </div>
                  </td>
                  <>
                      <td data-label="Current version" class="nw">
                        <code>{shortId(li.head)}</code>
                      </td>
                      <td data-label="Last change" class="nw" data-testid={"layer-time-" + l}>
                        <Time ms={li.last_commit_at} /> <span class="muted">({clock(li.last_commit_at)}{li.last_commit_device ? ` by ${li.last_commit_device}` : ""})</span>
                      </td>
                      <td data-label="Size" class="nw num">
                        {bytes(li.size)}
                      </td>
                      <td data-label="Versions kept" class="nw num">
                        {li.commits}
                      </td>
                  </>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </section>
  );
}

function VariantsPanel({ rows, summary }: { rows: VRow[]; summary: string }) {
  if (rows.length === 0) return null; // nothing to list: the status in the page header already says no computer reports it
  return (
    <section class="block" aria-label="Your computers">
      <header>
        <h2>Your computers</h2>
        <span class="sub">Which computers have this profile, in which browser.</span>
      </header>
      <div class="card scroll-x">
          <table class="t stackable">
            <thead>
              <tr>
                <th>Computer</th>
                <th>Browser</th>
                <th>Name there</th>
                <th>State</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.device.id + r.v.family + r.v.local_name}>
                  <td data-label="Computer" class="nm">
                    {r.device.name}
                  </td>
                  <td data-label="Browser">
                    <Chip family={r.v.family} />
                  </td>
                  <td data-label="Name there">{r.v.local_name}</td>
                  <td data-label="State">
                    <div class="row" style="gap:var(--s2)">
                      <VariantState r={r} summary={summary} />
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
    </section>
  );
}

// ---------- content ----------
function RemoteContentNote() {
  return (
    <section class="block">
      <header>
        <h2>Contents</h2>
      </header>
      <Banner level="info" title="This website cannot read your profiles">
        Everything is encrypted on your computers, so this page only sees sizes and times. To look at settings, bookmarks and add-ons, {OPEN_APP}.
      </Banner>
    </section>
  );
}

type CTab = "prefs" | "bookmarks" | "extensions" | "files";
function Inspector({ p, target, onClear }: { p: ProfileInfo; target: { layer: Layer; snapshot?: string } | null; onClear: () => void }) {
  const layers = LAYERS.filter((l) => p.layers[l]?.head);
  const [layer, setLayer] = useState<Layer>(layers[0] ?? "common");
  const [tab, setTab] = useState<CTab>("prefs");
  const cur: Layer = target?.layer ?? (layers.includes(layer) ? layer : layers[0] ?? "common");
  const snapshot = target?.snapshot;
  if (layers.length === 0) return null;
  return (
    <section class="block" aria-label="Contents" id="contents">
      <header>
        <h2>Contents</h2>
        <span class="sub">Decrypted on this computer, never uploaded.</span>
      </header>
      {snapshot && (
        <div style="margin-bottom:var(--s3)">
          <Banner level="info" title={`Looking inside an earlier version (${shortId(snapshot)}, ${familyName(cur)} part)`}>
            <button class="btn sm" onClick={onClear}>
              Back to the current version
            </button>
          </Banner>
        </div>
      )}
      <div class="tabs" role="tablist" aria-label="Part to look inside">
        {layers.map((l) => (
          <button key={l} role="tab" aria-selected={l === cur} onClick={() => (onClear(), setLayer(l))}>
            {familyName(l)}
          </button>
        ))}
      </div>
      <div class="tabs" role="tablist" aria-label="What to inspect">
        {([["prefs", "Settings"], ["bookmarks", "Bookmarks"], ["extensions", "Add-ons"], ["files", "Files"]] as [CTab, string][]).map(([k, label]) => (
          <button key={k} role="tab" aria-selected={tab === k} onClick={() => setTab(k)}>
            {label}
          </button>
        ))}
      </div>
      {tab === "extensions" ? <ExtensionsAll p={p} layers={layers} /> : <LayerView key={cur + (snapshot ?? "") + tab} pid={p.id} layer={cur} snapshot={snapshot} tab={tab} />}
    </section>
  );
}

function LayerView({ pid, layer, snapshot, tab }: { pid: string; layer: Layer; snapshot?: string; tab: CTab }) {
  const c = useAsync(() => local().content(pid, layer, snapshot), [pid, layer, snapshot]);
  const [q, setQ] = useState("");
  if (c.loading && !c.data) return <Loading what="Decrypting…" />;
  if (c.error) return <ErrorBox error={c.error} retry={c.reload} what="Could not read this version" />;
  const d = c.data!;
  if (tab === "prefs") {
    const f = q ? d.prefs.filter((r) => r.name.toLowerCase().includes(q.toLowerCase()) || r.value.toLowerCase().includes(q.toLowerCase())) : d.prefs;
    return (
      <div class="card">
        <div class="toolbar" style="padding:var(--s3) var(--s3) 0">
          <input class="input" type="search" placeholder={`Search ${d.pref_count} settings by name or value`} aria-label="Search settings" value={q} onInput={(e) => setQ((e.target as HTMLInputElement).value)} />
          <span class="muted small">
            {f.length} of {d.pref_count}
          </span>
        </div>
        {d.pref_count === 0 ? (
          <p class="muted" style="padding:12px">This part holds no settings.</p>
        ) : (
          <div class="scroll-x" style="max-height:420px;overflow:auto">
            <table class="t">
              <thead>
                <tr>
                  <th>Name</th>
                  <th>Value</th>
                </tr>
              </thead>
              <tbody>
                {f.slice(0, 600).map((r) => (
                  <tr key={r.name}>
                    <td class="k">{r.name}</td>
                    <td class="k">{r.value}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            {f.length > 600 && <p class="muted small" style="padding:8px 12px">Showing the first 600. Narrow the search to see more.</p>}
          </div>
        )}
      </div>
    );
  }
  if (tab === "bookmarks")
    return (
      <div class="card pad">
        {d.bookmarks.length === 0 ? (
          <p class="muted">No bookmarks in this part{layer === "common" ? "" : ". Bookmarks are in the shared part."}</p>
        ) : (
          <>
            <p class="muted small">
              {plural(d.bookmark_count, "bookmark")} in {plural(d.folder_count, "folder")}
            </p>
            <ul class="tree">
              {d.bookmarks.map((n) => (
                <BmNode key={n.guid} n={n} depth={0} />
              ))}
            </ul>
          </>
        )}
      </div>
    );
  return (
    <div class="card scroll-x" style="max-height:420px;overflow:auto">
      {d.files.length === 0 ? (
        <p class="muted" style="padding:12px">No plain files in this part.</p>
      ) : (
        <table class="t">
          <thead>
            <tr>
              <th>File</th>
              <th>Size</th>
            </tr>
          </thead>
          <tbody>
            {d.files.map((f) => (
              <tr key={f.path}>
                <td class="k">{f.path}</td>
                <td class="num">{bytes(f.size)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}

function BmNode({ n, depth }: { n: BookmarkNode; depth: number }) {
  if (!n.folder)
    return (
      <li>
        {n.title || n.url}
        {n.url && n.title !== n.url && <span class="bm-url">{n.url}</span>}
      </li>
    );
  return (
    <li>
      <details open={depth < 1}>
        <summary>
          {n.title || "(untitled folder)"} <span class="muted small">({n.children?.length ?? 0})</span>
        </summary>
        <ul>{(n.children ?? []).map((c) => <BmNode key={c.guid} n={c} depth={depth + 1} />)}</ul>
      </details>
    </li>
  );
}

function ExtensionsAll({ p, layers }: { p: ProfileInfo; layers: Layer[] }) {
  const all = useAsync(async () => {
    const res: LayerContent[] = await Promise.all(layers.map((l) => local().content(p.id, l)));
    return res.flatMap((c) => c.extensions).sort((a, b) => b.xpi_size + b.storage_size - (a.xpi_size + a.storage_size));
  }, [p.id, layers.join()]);
  if (all.loading && !all.data) return <Loading what="Decrypting…" />;
  if (all.error) return <ErrorBox error={all.error} retry={all.reload} />;
  const ext = all.data!;
  if (!ext.length) return <Empty title="No add-ons synced"><p>Add-ons installed in the profile appear here after the first sync. Built-in and temporary add-ons are never synced.</p></Empty>;
  return (
    <div class="card scroll-x">
      <table class="t stackable">
        <thead>
          <tr>
            <th>Add-on</th>
            <th>Version</th>
            <th>Synced in</th>
            <th>Size</th>
            <th>Why</th>
          </tr>
        </thead>
        <tbody>
          {ext.map((e) => (
            <tr key={e.layer + e.id}>
              <td data-label="Add-on">
                <strong>{e.name}</strong>
                <div class="muted small k">{e.id}</div>
              </td>
              <td data-label="Version">{e.version || "-"}</td>
              <td data-label="Synced in">
                <Chip family={e.layer} />
              </td>
              <td data-label="Size" class="small">
                {bytes(e.xpi_size + e.storage_size)}
                <div class="muted">add-on {bytes(e.xpi_size)}, storage {bytes(e.storage_size)}</div>
              </td>
              <td data-label="Why" class="small">
                {e.why}
                {!e.active && " (disabled)"}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
