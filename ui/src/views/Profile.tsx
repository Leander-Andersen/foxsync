import { Fragment } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";
import { variantRows, health, lastSync, type VRow } from "../derive";
import { absTime, bytes, clock, familyName, plural, shortId, OPEN_APP } from "../format";
import { cutText } from "../cut";
import { backend, go, isLocal, local, refresh, remote, toast, useAsync, useOverview, useReport, useRoute } from "../store";
import type { BookmarkNode, Family, JobState, Layer, LayerContent, LocalMapping, ProfileInfo, Snapshot } from "../types";
import { LAYERS, familiesOf } from "../types";
import {
  Banner,
  Chip,
  ConfirmDialog,
  Dialog,
  Empty,
  ErrorBox,
  HealthMark,
  IconMerge,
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
import { isActive, useQueue, useQueueFinished } from "../queue";
import { undoDelete } from "./DeletedProfiles";
import { EnterKeyHint } from "./RecoveryKey";
import { AddToBrowserDialog, CopyDialog, LinkExistingDialog, UnlinkDialog } from "./Manage";
import { SyncReportView, runSyncJob } from "../syncrun";

export function Profile({ id }: { id: string }) {
  const { data: ov, loading, updatedAt } = useOverview();
  const [dlg, setDlg] = useState<null | "rename" | "delete">(null);
  const [inspect, setInspect] = useState<{ layer: Layer; snapshot?: string } | null>(null);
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
          Deleted {absTime(gone.deleted_at!)}. It is hidden from every device and no longer syncs. The server keeps its data for 30 days{backend.canAdmin ? ", so you can undo this until then" : ""}; then it is removed for good (the day is shown with the deleted profiles on the <a href="#/">overview</a>). Computers that had it linked have unlinked their local copy and kept it; undoing does not link them again.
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
        <PageHead title="Profile not found" crumbs={[{ label: "Overview", href: "#/" }, { label: "Profile not found" }]} />
        <Empty title="No such profile">
          <p>
            It may have been deleted, or this link is from another account. <a href="#/">Back to all profiles</a>.
          </p>
        </Empty>
      </>
    );
  const rows = variantRows(ov, p.id);
  const need = ov.keys?.needs.find((n) => n.profile_id === p.id);
  const notLinked = !!ov.notices?.some((n) => n.logical_id === p.id) && !(ov.local ?? []).some((m) => m.logical_id === p.id);
  const h = notLinked ? { level: "warn" as const, label: "Not linked on this computer", tip: "This profile was deleted and restored. Press Link again above." } : health(rows, p);
  return (
    <>
      <PageHead title={p.name} crumbs={[{ label: "Overview", href: "#/" }, { label: p.name }]} sub={<>Created {absTime(p.created_at).slice(0, 10)}. Id <code>{p.id}</code></>}>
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
        <ConfirmDialog
          title={`Delete "${p.name}"?`}
          confirmLabel="Delete profile"
          danger
          typeToConfirm={p.name}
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
              You deleted this profile's local copy there and asked to delete the synced copy too. Nothing is deleted until you type its name and confirm here.
            </Banner>
          )}
          <p>
            This hides the profile from every device and stops syncing it. Nothing is erased from the server right away (it is a soft delete), but devices will no longer find it. Local browser profiles on your computers are not touched.
          </p>
        </ConfirmDialog>
      )}

      {need && (
        <Banner level="warn" title="This computer does not have this profile's encryption key">
          The profile is encrypted with key <code>{need.key_id.slice(-8)}</code>. Syncing, restoring and reading it are skipped here until the key is shared from a device that has it (Devices, Share key), or with its recovery key: <EnterKeyHint />.
        </Banner>
      )}
      {isLocal() && !need && <LocalActions p={p} />}
      <LayersPanel p={p} />
      <VariantsPanel rows={rows} summary={h.label} />
      <History p={p} onInspect={(layer, snapshot) => setInspect({ layer, snapshot })} />
      {isLocal() ? need ? null : <Inspector p={p} target={inspect} onClear={() => setInspect(null)} /> : <RemoteContentNote />}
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
        <div class="hint">This is the logical profile's name on every device. Local browser profile names do not change.</div>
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
  const runSync = async () => {
    const r = await sync.run((onP) => runSyncJob(p.id, "profiles/" + p.id + "/sync", { action: "sync" }, (j: JobState) => onP(j.progress)));
    if (r) toast(r.ok ? "Sync finished" : "Sync did not finish cleanly", !r.ok);
  };
  return (
    <section class="block" aria-label="This computer">
      <header>
        <h2>On this computer</h2>
        <span class="sub">{mine.length ? plural(mine.length, "local profile") + " linked" : "No local profile is linked to this yet"}</span>
      </header>
      <div class="card pad stack">
        <div class="actionrow">
          <button class="btn primary" data-testid="sync-now" onClick={runSync} disabled={sync.busy || mine.length === 0}>
            {sync.busy && <Spinner label="Syncing" />} Sync now
          </button>
          {familiesOf(p).map((f) => {
            const has = mine.find((m) => m.family === f);
            return has ? (
              <button key={f} class="btn" onClick={() => setOpen(f)} aria-label={`Open in ${familyName(f)}`}>
                Open in {familyName(f)}
              </button>
            ) : queued(f) ? (
              <button key={f} class="btn" data-testid={"add-" + f} disabled>
                {queued(f)!.state === "working" ? `Adding to ${familyName(f)}…` : `Queued for ${familyName(f)}`}
              </button>
            ) : (
              <button key={f} class="btn" data-testid={"add-" + f} onClick={() => setAdd(f)} title="Creates a linked profile in this browser, with the shared settings">
                Add to {familyName(f)}
              </button>
            );
          })}
        </div>
        <div class="actionrow minor">
          <span class="lead">Less common:</span>
          <button class="btn sm ghost" data-testid="copy-profile" onClick={() => setCopy(true)} title="A one-time copy that is not linked">
            Copy into a new profile…
          </button>
          <button class="btn sm ghost" data-testid="link-existing" onClick={() => setLinkEx(true)}>
            Link a local profile…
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
                    Push this look…
                  </button>
                  <button class="btn sm ghost" data-testid="use-local" onClick={() => setUseLoc(m)} title="Make this computer's copy the current version on the server">
                    Use this copy…
                  </button>
                  <button class="btn sm ghost" data-testid="unlink" onClick={() => setUnlink(m)} title="Stop syncing this browser profile with this synced profile">
                    Unlink…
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
      {copy && <CopyDialog p={p} onClose={() => setCopy(false)} />}
      {linkEx && <LinkExistingDialog p={p} onClose={() => (setLinkEx(false), maps.reload())} />}
      {pushLook && (
        <ConfirmDialog
          title="Push this look to every computer"
          confirmLabel="Push this look"
          onClose={() => setPushLook(null)}
          onConfirm={async () => {
            const r = await local().pushLook(p.id, pushLook.family);
            await refresh();
            toast(r.already ? "The synced look already is this one" : `The look of ${p.name} is pushed. Every computer applies it on its next sync.`);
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
        <ConfirmDialog
          title="Use this computer's copy"
          confirmLabel="Make it current"
          danger
          onClose={() => setUseLoc(null)}
          onConfirm={async () => {
            await local().job("use-local", { profile: useLoc.path });
            await refresh();
            toast(`This computer's ${familyName(useLoc.family)} copy of ${p.name} is now the current version.`);
          }}
        >
          <p>
            The {familyName(useLoc.family)} profile <strong>{useLoc.local_name}</strong> on this computer becomes the current version of <strong>{p.name}</strong> on the server.
          </p>
          <ul class="small">
            <li>Changes other computers made since this one last synced are not merged in. They stay in the history, so you can make them current again.</li>
            <li>The other computers apply this version on their next sync, when their browser is closed. Each keeps a backup of what it replaces.</li>
            <li>Use it when the server's version is wrong, for example after a restore that the computers refuse.</li>
          </ul>
        </ConfirmDialog>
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
              This creates a new {familyName(family)} profile named "{p.name}" next to your {other} one, fills it from the shared settings, and links both so they stay together.
            </p>
            <div class="grid cols-2">
              <div class="card pad">
                <h3>Shared by both browsers</h3>
                <p class="small muted">Bookmarks, most preferences, user.js, userChrome.css, containers, and extensions that work in both browsers.</p>
              </div>
              <div class="card pad">
                <h3>Stays with each browser</h3>
                <p class="small muted">History, search engines, window layout, {familyName(family)}-only or {other}-only preferences and extensions.</p>
              </div>
            </div>
          </>
        )}
        {exists && <p>foxsync first brings the profile up to date, then starts {familyName(family)}.</p>}
        <ProgressLines lines={a.progress} />
        {a.error && <ErrorBox error={a.error} what={a.error.message.toLowerCase().includes("not found") || a.error.message.includes("no ") ? "Could not start the browser" : "Could not open"} />}
        {done && (
          <Banner level={done.in_use ? "info" : "ok"} title={done.in_use ? `${familyName(family)} already has this profile open` : `${familyName(family)} was started`}>
            {done.created ? "The linked profile was created. " : ""}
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
    edge: "Edge only",
  };
  return (
    <section class="block" aria-label="Layers">
      <header>
        <h2>Layers</h2>
        <span class="sub">Each layer is its own history. A browser profile is the common layer plus its own.</span>
      </header>
      <div class="card scroll-x">
        <table class="t layers stackable">
          <thead>
            <tr>
              <th>Layer</th>
              <th>Version</th>
              <th>Last change</th>
              <th>Size</th>
              <th title="Versions kept on the server">Kept</th>
            </tr>
          </thead>
          <tbody>
            {LAYERS.map((l) => {
              const li = p.layers[l];
              return (
                <tr key={l}>
                  <td data-label="Layer">
                    <div class="layer-name">
                      <Chip family={l} />
                      <span class="muted">{what[l]}</span>
                    </div>
                  </td>
                  {li.head ? (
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
                  ) : (
                    <td colSpan={4} class="muted">
                      Nothing uploaded yet. {l === "common" ? "It fills when a device syncs this profile." : `It fills when a ${familyName(l)} profile syncs.`}
                    </td>
                  )}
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
    <section class="block" aria-label="Variants per device">
      <header>
        <h2>Devices and variants</h2>
        <span class="sub">Which computers have this profile, in which browser.</span>
      </header>
      <div class="card scroll-x">
          <table class="t stackable">
            <thead>
              <tr>
                <th>Device</th>
                <th>Browser</th>
                <th>Local profile</th>
                <th>State</th>
                <th>Last upload</th>
                <th>Last applied</th>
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
                  <td data-label="Local profile">{r.v.local_name}</td>
                  <td data-label="State">
                    <div class="row" style="gap:var(--s2)">
                      <VariantState r={r} summary={summary} />
                    </div>
                  </td>
                  <td data-label="Last upload">
                    <Time ms={r.v.last_push_at} />
                  </td>
                  <td data-label="Last applied">
                    <Time ms={r.v.last_apply_at} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
    </section>
  );
}

// ---------- history ----------
function History({ p, onInspect }: { p: ProfileInfo; onInspect: (layer: Layer, snapshot: string) => void }) {
  const layers = LAYERS.filter((l) => p.layers[l].head);
  const [layer, setLayer] = useState<Layer>(layers[0] ?? "common");
  if (layers.length === 0) return null; // no versions yet: nothing to show
  const cur = layers.includes(layer) ? layer : layers[0]!;
  return (
    <section class="block" aria-label="History">
      <header>
        <h2>History</h2>
        <span class="sub">Newest first. A merge happens when two devices changed the same layer at the same time.</span>
      </header>
      <div class="tabs" role="tablist" aria-label="Layer">
        {layers.map((l) => (
          <button key={l} role="tab" aria-selected={l === cur} onClick={() => setLayer(l)}>
            {familyName(l)} <span class="muted small">({p.layers[l].commits})</span>
          </button>
        ))}
      </div>
      <Timeline key={p.id + cur + p.layers[cur].head} p={p} layer={cur} onInspect={onInspect} />
    </section>
  );
}

function Timeline({ p, layer, onInspect }: { p: ProfileInfo; layer: Layer; onInspect: (layer: Layer, snapshot: string) => void }) {
  const [items, setItems] = useState<Snapshot[]>([]);
  const [next, setNext] = useState<string | null>(null);
  const [head, setHead] = useState<string | null>(null);
  const [target, setTarget] = useState<Snapshot | null>(null);
  const [makeCur, setMakeCur] = useState<Snapshot | null>(null);
  const a = useAction();
  const loadPage = async (before?: string) => {
    const page = await a.run(() => backend.history(p.id, layer, before));
    if (page) {
      setItems((cur) => (before ? [...cur, ...page.snapshots] : page.snapshots));
      setNext(page.next_before);
      setHead(page.head);
    }
  };
  useEffect(() => {
    void loadPage();
  }, []);
  const byId = new Map(items.map((s) => [s.id, s]));
  return (
    <div class="card">
      {a.error && <ErrorBox error={a.error} retry={() => loadPage()} what="Could not load the history" />}
      {!items.length && a.busy && <Loading what="Loading history…" />}
      <ol class="timeline" aria-label={`${familyName(layer)} history`}>
        {items.map((s, i) => {
          const isHead = s.id === head;
          const isMerge = !!s.merge_parent_id;
          const mp = s.merge_parent_id ? byId.get(s.merge_parent_id) : undefined;
          return (
            <li key={s.id} class={"tl" + (isHead ? " head" : "") + (isMerge ? " merge" : "") + (i === items.length - 1 && !next ? " last" : "")}>
              <span class="dot">{isMerge && <IconMerge />}</span>
              <div class="line1">
                {isHead && <Pill level="ok">Current</Pill>}
                {isMerge && <Pill level="info">Merge</Pill>}
                <span class="nm">{s.device_name ?? "unknown device"}</span>
                <span class="muted">
                  <Time ms={s.created_at} />
                </span>
                <span class="muted small num">{bytes(s.size)}</span>
                <span class="acts row">
                  {isLocal() && (
                    <button class="btn sm" onClick={() => onInspect(layer, s.id)}>
                      Inspect
                    </button>
                  )}
                  {!isHead && !backend.canAdmin && (
                    <button class="btn sm" data-testid="make-current" onClick={() => setMakeCur(s)} title="Make this version the current one on every computer">
                      Make current…
                    </button>
                  )}
                  {!isHead && (
                    <button class="btn sm" onClick={() => setTarget(s)}>
                      {backend.canAdmin ? "Make current…" : "Restore here…"}
                    </button>
                  )}
                </span>
              </div>
              <div class="meta">
                <code>{shortId(s.id)}</code>
                {isMerge &&
                  ` merged the changes of ${mp ? mp.device_name ?? "another device" : "version " + shortId(s.merge_parent_id)} with ${s.parent_id ? "the version before it" : "the server"}`}
                {!s.parent_id && " first version"}
              </div>
            </li>
          );
        })}
      </ol>
      {next && (
        <div style="padding:var(--s3) var(--s4)">
          <button class="btn" disabled={a.busy} onClick={() => loadPage(next)}>
            {a.busy && <Spinner />} Older versions
          </button>
        </div>
      )}
      {target && backend.canAdmin && (
        <Dialog
          title="Make this version current"
          onClose={() => setTarget(null)}
          footer={
            <button class="btn" onClick={() => setTarget(null)}>
              Close
            </button>
          }
        >
          <p>
            Do this from foxsync on one of your computers: open foxsync, go to <strong>{p.name}</strong>, History, and choose <strong>Make current…</strong> on this version
            (<code>{shortId(target.id)}</code>).
          </p>
          <p class="small muted">
            The computers only accept a current version that one of them stamped as newer than anything they have seen, so the server cannot move it back on its own: every computer would refuse it as a rollback.
          </p>
        </Dialog>
      )}
      {makeCur && (
        <ConfirmDialog
          title="Make this version current"
          confirmLabel="Make current"
          onClose={() => setMakeCur(null)}
          onConfirm={async () => {
            await local().job("make-current", { profile: p.id, layer, snapshot: makeCur.id });
            await refresh();
            await loadPage();
            toast(`The ${familyName(layer)} version ${shortId(makeCur.id)} is current again.`);
          }}
        >
          <RollbackExplain layer={layer} s={makeCur} remote />
        </ConfirmDialog>
      )}
      {target && !backend.canAdmin && <RestoreDialog p={p} layer={layer} s={target} onClose={() => setTarget(null)} onDone={() => void loadPage()} />}
    </div>
  );
}

function RollbackExplain({ layer, s, remote: isRemote }: { layer: Layer; s: Snapshot; remote?: boolean }) {
  return (
    <>
      <p>
        <strong>{familyName(layer)}</strong> version from <strong>{absTime(s.created_at)}</strong> by {s.device_name ?? "an unknown device"} (<Time ms={s.created_at} />).
      </p>
      {isRemote ? (
        <ul class="small">
          <li>This computer saves this {familyName(layer)} version again as the newest one, so every computer accepts it. Newer versions stay in the history; nothing is deleted.</li>
          <li>Each device picks it up on its next sync, when its browser is closed. It keeps a backup of what it replaces.</li>
          <li>A device with unsynced local changes merges them with this older version instead of losing them.</li>
        </ul>
      ) : (
        <ul class="small">
          <li>This computer's profile files for the {familyName(layer)} layer are replaced by this version. A backup of the current files is saved first.</li>
          <li>The browser must be closed.</li>
          <li>The next sync uploads the restored content as a new version on top of the current one, so your other devices follow. The history is not rewritten.</li>
        </ul>
      )}
    </>
  );
}

function RestoreDialog({ p, layer, s, onClose, onDone }: { p: ProfileInfo; layer: Layer; s: Snapshot; onClose: () => void; onDone: () => void }) {
  const maps = useAsync(() => local().localOverviewExtras(), []);
  const [path, setPath] = useState("");
  const a = useAction();
  const cand = (maps.data?.local ?? []).filter((m) => m.logical_id === p.id && (layer === "common" || m.family === layer));
  const chosen = path || (cand.length === 1 ? cand[0]!.path : "");
  const run = async () => {
    const r = await a.run((onP) => local().job("profiles/" + p.id + "/restore", { path: chosen, snapshot: s.id, confirm: s.id }, (j: JobState) => onP(j.progress)));
    if (r) {
      const kept = (r.kept as string[] | null) ?? [];
      toast("Brought back. The files from before are saved as a backup." + (kept.length ? ` Not replaced, kept as on this computer: ${kept.join(", ")}.` : ""));
      await refresh();
      onDone();
      onClose();
    }
  };
  const target = cand.find((m) => m.path === chosen);
  // the browser may be closed while the dialog is open: look again every two seconds
  const [wasOpen, setWasOpen] = useState(false);
  useEffect(() => {
    if (target?.in_use) setWasOpen(true);
    if (!target?.in_use) return;
    const t = setInterval(maps.reload, 2000);
    return () => clearInterval(t);
  }, [target?.in_use]);
  return (
    <Dialog
      title="Restore this version on this computer"
      onClose={onClose}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            Cancel
          </button>
          <button class="btn primary" onClick={run} disabled={a.busy || !chosen || !!target?.in_use}>
            {a.busy && <Spinner />} Restore
          </button>
        </>
      }
    >
      <div class="stack">
        <RollbackExplain layer={layer} s={s} />
        {maps.loading && !maps.data && <Loading />}
        {!maps.loading && cand.length === 0 && <Banner level="warn" title="Nothing to restore into">No local {layer === "common" ? "" : familyName(layer) + " "}profile of "{p.name}" is linked on this computer.</Banner>}
        {cand.length > 1 && (
          <label class="field">
            Restore into
            <select class="input" value={chosen} onChange={(e) => setPath((e.target as HTMLSelectElement).value)}>
              <option value="">Choose a profile…</option>
              {cand.map((m) => (
                <option key={m.path} value={m.path}>
                  {familyName(m.family)}: {m.local_name}
                </option>
              ))}
            </select>
          </label>
        )}
        {target?.in_use && <Banner level="warn" title="That browser profile is open">Close it first; foxsync never changes a profile while it is running.</Banner>}
        {wasOpen && target && !target.in_use && (
          <p role="status" data-testid="browser-closed">
            {familyName(target.family)} is closed now.
          </p>
        )}
        <ProgressLines lines={a.progress} />
        {a.error && <ErrorBox error={a.error} what="Could not restore" />}
      </div>
    </Dialog>
  );
}

// ---------- content ----------
function RemoteContentNote() {
  return (
    <section class="block">
      <header>
        <h2>Contents</h2>
      </header>
      <Banner level="info" title="The web app cannot read profile content">
        Everything is end-to-end encrypted, so the server (and this page) only sees ids, sizes and times. To inspect preferences, bookmarks and extensions, {OPEN_APP} on one of your computers.
      </Banner>
    </section>
  );
}

type CTab = "prefs" | "bookmarks" | "extensions" | "files";
function Inspector({ p, target, onClear }: { p: ProfileInfo; target: { layer: Layer; snapshot?: string } | null; onClear: () => void }) {
  const layers = LAYERS.filter((l) => p.layers[l].head);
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
          <Banner level="info" title={`Inspecting an older version (${shortId(snapshot)}) of the ${familyName(cur)} layer`}>
            <button class="btn sm" onClick={onClear}>
              Back to the current version
            </button>
          </Banner>
        </div>
      )}
      <div class="tabs" role="tablist" aria-label="Layer to inspect">
        {layers.map((l) => (
          <button key={l} role="tab" aria-selected={l === cur} onClick={() => (onClear(), setLayer(l))}>
            {familyName(l)}
          </button>
        ))}
      </div>
      <div class="tabs" role="tablist" aria-label="What to inspect">
        {([["prefs", "Preferences"], ["bookmarks", "Bookmarks"], ["extensions", "Extensions"], ["files", "Files"]] as [CTab, string][]).map(([k, label]) => (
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
          <input class="input" type="search" placeholder={`Search ${d.pref_count} preferences by name or value`} aria-label="Search preferences" value={q} onInput={(e) => setQ((e.target as HTMLInputElement).value)} />
          <span class="muted small">
            {f.length} of {d.pref_count}
          </span>
        </div>
        {d.pref_count === 0 ? (
          <p class="muted" style="padding:12px">This layer holds no preferences.</p>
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
          <p class="muted">No bookmarks in this layer{layer === "common" ? "" : ". Bookmarks live in the common layer."}</p>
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
        <p class="muted" style="padding:12px">No plain files in this layer.</p>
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
  if (!ext.length) return <Empty title="No extensions synced"><p>Add-ons installed in the profile appear here after the first sync. Built-in and temporary add-ons are never synced.</p></Empty>;
  return (
    <div class="card scroll-x">
      <table class="t stackable">
        <thead>
          <tr>
            <th>Extension</th>
            <th>Version</th>
            <th>Synced in</th>
            <th>Size</th>
            <th>Why</th>
          </tr>
        </thead>
        <tbody>
          {ext.map((e) => (
            <tr key={e.layer + e.id}>
              <td data-label="Extension">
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
