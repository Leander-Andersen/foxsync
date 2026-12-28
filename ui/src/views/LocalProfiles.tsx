import { useQueueFinished } from "../queue";
import { useState } from "preact/hooks";
import { bytes, CHROMIUM_NOT_YET, familyName, isChromiumBrowser, plural } from "../format";
import { go, local, refresh, toast, useAsync, useOverview } from "../store";
import type { JobState, LocalProfile, ProfileInfo, TrashEntry } from "../types";
import { FAMILIES } from "../types";
import { Banner, Chip, ConfirmDialog, Dialog, Path, Empty, ErrorBox, IconChevron, Loading, PageHead, Pill, ProgressLines, RefreshBar, Spinner, useAction } from "../ui";
import { DeleteLocalDialog, NewProfileDialog, UnlinkDialog } from "./Manage";

export function LocalProfiles() {
  const qdone = useQueueFinished();
  const lp = useAsync(() => local().localProfiles(), [qdone]);
  const unreadable = useAsync(() => local().unreadableBrowsers(), [qdone]);
  const [linking, setLinking] = useState<LocalProfile | null>(null);
  const [unlinking, setUnlinking] = useState<LocalProfile | null>(null);
  const [deleting, setDeleting] = useState<LocalProfile | null>(null);
  const [creating, setCreating] = useState(false);
  if (lp.loading && !lp.data) return <Loading what="Looking for browser profiles…" />;
  if (lp.error) return <ErrorBox error={lp.error} retry={lp.reload} what="Could not list local profiles" />;
  const ps = lp.data!;
  const roots = [...new Set(ps.map((p) => p.family + "\0" + p.root))];
  return (
    <>
      <PageHead title="This computer" sub="Browser profiles found here (Firefox, Waterfox, Chromium, Chrome, Brave, Vivaldi, Edge, Opera, Opera GX), and which are synced.">
        <button class="btn primary" data-testid="new-profile" onClick={() => setCreating(true)}>
          New empty profile…
        </button>
        <RefreshBar onRefresh={lp.reload} loading={lp.loading} updatedAt={lp.updatedAt} label="Rescan" />
      </PageHead>
      {(unreadable.data ?? []).map((u) => (
        <Banner key={u.browser + u.why} level="warn" title={u.browser ? `${familyName(u.browser)} is not listed` : u.why}>
          {u.browser && u.why[0]!.toUpperCase() + u.why.slice(1) + "."}
        </Banner>
      ))}
      {ps.length === 0 ? (
        <Empty title="No browser profiles found">
          <p>foxsync looked in the usual places for Firefox (including Flatpak and Snap), Waterfox, Chromium, Chrome, Brave, Vivaldi, Edge, Opera and Opera GX. Start the browser once so it creates a profile, then rescan.</p>
        </Empty>
      ) : (
        roots.map((k) => {
          const [fam, root] = k.split("\0") as [string, string];
          const group = ps.filter((p) => p.family === fam && p.root === root);
          return (
            <section class="block" key={k} aria-label={`${familyName(fam)} profiles in ${root}`}>
              <header>
                <h2>
                  <Chip family={fam} />
                </h2>
                <Path path={root} />
              </header>
              <div class="card scroll-x">
                <table class="t stackable rows">
                  <thead>
                    <tr>
                      <th>Profile</th>
                      <th>State</th>
                      <th>Synced with</th>
                      <th />
                      <th />
                    </tr>
                  </thead>
                  <tbody>
                    {group.map((p) => (
                      <tr key={p.path} class="clickable" data-testid="local-row">
                        <td data-label="Profile">
                          <a class="stretch" href={localHref(p)} title={p.logical_id ? "Open the synced profile" : "Show details and actions"}>
                            <span class="nm">{p.name}</span>
                          </a>{" "}
                          {p.default && <Pill level="neutral">Default</Pill>}
                          <Path path={p.path} />
                          {p.no_delete && <div class="small muted nodelete" data-testid="no-delete">{p.no_delete}</div>}
                          {p.store && p.store.items.length > 0 && <StoreList p={p} onDone={lp.reload} />}
                          {p.other_history && <OtherHistory p={p} onDone={lp.reload} />}
                        </td>
                        <td data-label="State">
                          <LocalStatePills p={p} />
                        </td>
                        <td data-label="Synced with">
                          {p.logical_id ? <span>{p.logical_name}</span> : <span class="muted">Not synced</span>}
                        </td>
                        <td class="act-cell">
                          <div class="row" style="gap:var(--s2);justify-content:flex-end">
                            {p.unregistered ? (
                              <>
                                <RegisterButton p={p} onDone={lp.reload} />
                                {p.logical_id && (
                                  <button class="btn sm" onClick={() => setUnlinking(p)} title="Stop syncing this browser profile with its synced profile">
                                    Stop syncing…
                                  </button>
                                )}
                              </>
                            ) : !p.logical_id ? (
                              <button class="btn sm" disabled={!p.exists} onClick={() => setLinking(p)} title={p.empty ? "This profile was never used: it can follow a synced profile and is filled from it" : undefined}>
                                Sync…
                              </button>
                            ) : (
                              <button class="btn sm" onClick={() => setUnlinking(p)} title="Stop syncing this browser profile with its synced profile">
                                Stop syncing…
                              </button>
                            )}
                            {p.not_in_switcher && p.logical_id && !p.unregistered && <SwitcherButton p={p} onDone={lp.reload} />}
                            {!p.no_delete && (
                              <button
                                class="btn sm ghost danger"
                                disabled={!p.exists}
                                onClick={() => setDeleting(p)}
                                title={p.in_use ? "Close the browser first" : "Move this profile to the trash"}
                              >
                                Delete…
                              </button>
                            )}
                          </div>
                        </td>
                        <td class="chev-cell">
                          <IconChevron class="chev" />
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>
          );
        })
      )}
      <TrashSection key={String(lp.updatedAt)} onChanged={lp.reload} />
      {linking && <LinkDialog p={linking} onClose={() => (setLinking(null), lp.reload())} />}
      {creating && <NewProfileDialog onClose={() => (setCreating(false), lp.reload())} />}
      {unlinking && <UnlinkDialog path={unlinking.path} name={unlinking.name} logical={unlinking.logical_name ?? ""} onClose={() => setUnlinking(null)} onDone={lp.reload} />}
      {deleting && <DeleteLocalDialog lp={deleting} onClose={() => setDeleting(null)} onDone={lp.reload} />}
    </>
  );
}

const STORE_STATE = { installed: "Installed", waiting: "Waiting for the browser's next start", "by-hand": "Install by hand" };

// StoreList: what the synced profile has from a browser's store, and the switch for installing it by itself. It sits
// above the row's stretched link so that it can be used on its own.
function StoreList({ p, onDone }: { p: LocalProfile; onDone: () => void }) {
  const st = p.store!;
  const open = st.items.filter((i) => i.state !== "installed").length;
  const set = async (on: boolean) => {
    try {
      await local().setStoreAuto(p.path, on);
    } catch (e) {
      toast(String(e), true);
    }
    onDone();
  };
  return (
    <details class="storelist small" data-testid="store-list">
      <summary>
        Extensions from the store: {st.items.length}
        {open > 0 && `, ${open} not installed here`}
      </summary>
      {!st.list_only && (
        <label class="row">
          <input type="checkbox" checked={st.auto} onChange={(e) => void set((e.target as HTMLInputElement).checked)} />
          <span>Install them by themselves</span>
        </label>
      )}
      {st.note && <p class="muted">{st.note}</p>}
      <ul>
        {st.items.map((i) => (
          <li key={i.id}>
            <span class="storestate">{STORE_STATE[i.state]}</span>{" "}
            <a href={i.link} target="_blank" rel="noreferrer" title={`Store code: ${i.id}`}>
              {i.name || (i.kind === "theme" ? "Unknown theme" : "Unknown extension")}
            </a>
            {i.kind === "theme" && i.name && <span class="muted"> (theme)</span>}
            {i.why && <div class="muted">{i.why}</div>}
          </li>
        ))}
      </ul>
    </details>
  );
}

// OtherHistory: the synced profile's choice to add the history of its other browsers, off unless switched on.
function OtherHistory({ p, onDone }: { p: LocalProfile; onDone: () => void }) {
  const h = p.other_history!;
  const set = async (on: boolean) => {
    try {
      await local().setOtherHistory(p.path, on);
    } catch (e) {
      toast(String(e), true);
    }
    onDone();
  };
  return (
    <details class="storelist small" data-testid="other-history">
      <summary>History from other browsers: {h.on ? "on" : "off"}</summary>
      <label class="row">
        <input type="checkbox" checked={h.on} onChange={(e) => void set((e.target as HTMLInputElement).checked)} />
        <span>Add the history of the other browsers</span>
      </label>
      <p class="muted">
        Pages visited in the other browsers of this synced profile are added to each one's history while it is closed, on all its computers. Chrome-family browsers only. Deleting a page here does
        not delete it in browsers that already have it, but it is not passed on to others.
      </p>
      {h.on && h.note && <p>{h.note}</p>}
    </details>
  );
}

export const localHref = (p: LocalProfile) => (p.logical_id && !p.unregistered ? `#/profile/${p.logical_id}` : `#/local/${encodeURIComponent(p.path)}`);

function LocalStatePills({ p }: { p: LocalProfile }) {
  return (
    <div class="row" style="gap:var(--s2)">
      {!p.exists && <Pill level="bad">Folder missing</Pill>}
      {p.in_use && <Pill level="info" title={p.in_use_why}>Open now</Pill>}
      {p.legacy && <Pill level="neutral" title="Created by an old Waterfox version and unused">Legacy</Pill>}
      {p.empty && p.exists && <Pill level="neutral" title="Has no preferences or bookmarks: the browser never ran on it">Empty</Pill>}
      {p.unregistered && <Pill level="warn" title="This folder is not in the browser's profile list, so the browser does not show it">Not registered</Pill>}
      {p.guard && <Pill level="bad">Opened with {familyName(p.guard.seen)}</Pill>}
      {p.exists && !p.in_use && !p.empty && !p.guard && !p.unregistered && <span class="muted small nowrap">Closed</span>}
    </div>
  );
}

/** The page behind an unlinked (or any) local profile: where it lives, what state it is in, and every action on it. */
export function LocalProfileDetail({ path }: { path: string }) {
  const qdone = useQueueFinished();
  const lp = useAsync(() => local().localProfiles(), [qdone]);
  const [linking, setLinking] = useState(false);
  const [unlinking, setUnlinking] = useState(false);
  const [deleting, setDeleting] = useState(false);
  if (lp.loading && !lp.data) return <Loading what="Looking for browser profiles…" />;
  if (lp.error) return <ErrorBox error={lp.error} retry={lp.reload} what="Could not list local profiles" />;
  const p = (lp.data ?? []).find((x) => x.path === path);
  if (!p)
    return (
      <>
        <PageHead title="Profile not found" crumbs={[{ label: "This computer", href: "#/local" }, { label: "Profile not found" }]} />
        <Empty title="This folder is not listed any more">
          <p>
            It may have been deleted or moved to the trash. <a href="#/local">Back to this computer</a>.
          </p>
        </Empty>
      </>
    );
  const crumbs = [{ label: "This computer", href: "#/local" }, { label: p.name }];
  const gone = () => go("/local");
  return (
    <>
      <PageHead title={p.name} crumbs={crumbs} sub={p.logical_id ? <>Synced with <a href={`#/profile/${p.logical_id}`}>{p.logical_name}</a></> : "Not synced"}>
        <Chip family={p.family} />
        <RefreshBar onRefresh={lp.reload} loading={lp.loading} updatedAt={lp.updatedAt} label="Rescan" />
      </PageHead>
      {p.unregistered && p.logical_id && (
        <Banner level="warn" title={`${familyName(p.family)} no longer lists this profile`}>
          It still syncs, but the browser does not show it. If you removed it in the browser's profile manager on purpose, choose Stop syncing. Otherwise choose Re-register to list it again (the browser must be closed).
        </Banner>
      )}
      <section class="block" aria-label="Actions">
        <header>
          <h2>Actions</h2>
          <span class="sub">{p.logical_id ? "This profile syncs with a synced profile." : "Sync it to share it with your other computers."}</span>
        </header>
        <div class="card pad stack">
          <div class="actionbar" data-testid="local-actions">
            {p.logical_id && (
              <a class="btn primary" href={`#/profile/${p.logical_id}`}>
                Open the synced profile
              </a>
            )}
            {p.unregistered ? (
              <>
                <RegisterButton p={p} onDone={lp.reload} />
                {p.logical_id && (
                  <button class="btn" data-testid="detail-unlink" onClick={() => setUnlinking(true)} title="Stop syncing this browser profile with its synced profile">
                    Stop syncing…
                  </button>
                )}
              </>
            ) : !p.logical_id ? (
              <button class="btn primary" disabled={!p.exists} data-testid="detail-link" onClick={() => setLinking(true)} title={p.empty ? "This profile was never used: it can follow a synced profile and is filled from it" : undefined}>
                Sync…
              </button>
            ) : (
              <button class="btn" data-testid="detail-unlink" onClick={() => setUnlinking(true)} title="Stop syncing this browser profile with its synced profile">
                Stop syncing…
              </button>
            )}
            {!p.no_delete && (
              <button class="btn danger" data-testid="detail-delete" disabled={!p.exists} onClick={() => setDeleting(true)} title={p.in_use ? "Close the browser first" : "Move this profile to the trash"}>
                Delete…
              </button>
            )}
          </div>
          {p.no_delete && <p class="small muted" data-testid="no-delete">{p.no_delete}</p>}
          {!p.logical_id && !p.unregistered && (
            <p class="muted small" style="margin-bottom:0">
              Sync creates a new synced profile from this one, or adds it to an existing one. Once it is synced you can also add it to the other browser or copy it from the synced profile's page.
            </p>
          )}
        </div>
      </section>
      <section class="block" aria-label="Details">
        <header>
          <h2>Details</h2>
        </header>
        <div class="card pad">
          <dl class="kv">
            <dt>Browser</dt>
            <dd>
              <Chip family={p.family} />
            </dd>
            <dt>Folder</dt>
            <dd><Path path={p.path} keep={4} /></dd>
            <dt>Profile list in</dt>
            <dd><Path path={p.root} keep={4} /></dd>
            <dt>Profile group</dt>
            <dd>{p.group ? <code>{p.group}</code> : <span class="muted">none (a classic profile)</span>}</dd>
            <dt>State</dt>
            <dd>
              <LocalStatePills p={p} /> {p.default && <Pill level="neutral">Default</Pill>}
              {p.in_use_why && <div class="muted small">{p.in_use_why}</div>}
            </dd>
            <dt>Synced with</dt>
            <dd>{p.logical_id ? <a href={`#/profile/${p.logical_id}`}>{p.logical_name}</a> : <span class="muted">Not synced</span>}</dd>
            {p.last_version && (
              <>
                <dt>Last version</dt>
                <dd>
                  <code>{p.last_version.slice(0, 12)}</code>
                </dd>
              </>
            )}
          </dl>
        </div>
      </section>
      {linking && <LinkDialog p={p} onClose={() => (setLinking(false), lp.reload())} />}
      {unlinking && <UnlinkDialog path={p.path} name={p.name} logical={p.logical_name ?? ""} onClose={() => setUnlinking(false)} onDone={lp.reload} />}
      {deleting && <DeleteLocalDialog lp={p} onClose={() => setDeleting(false)} onDone={gone} />}
    </>
  );
}

function RegisterButton({ p, onDone }: { p: LocalProfile; onDone: () => void }) {
  const a = useAction();
  return (
    <button
      class="btn sm"
      data-testid="register-profile"
      disabled={a.busy}
      title="Add this folder to the browser's profile list again (profiles.ini and the Profile Groups store). The browser must be closed."
      onClick={async () => {
        const r = await a.run(() => local().registerProfile(p.path));
        if (r) {
          toast(`"${r.name}" is registered again. Restart ${familyName(p.family)} to see it.`);
          await refresh();
          onDone();
        }
      }}
    >
      {a.busy && <Spinner />} Re-register
    </button>
  );
}

function SwitcherButton({ p, onDone }: { p: LocalProfile; onDone: () => void }) {
  const a = useAction();
  return (
    <button
      class="btn sm"
      data-testid="add-to-switcher"
      disabled={a.busy || p.in_use}
      title={`${familyName(p.family)}'s profile switcher does not list this profile yet. This adds it to the switcher's list. The browser must be closed.`}
      onClick={async () => {
        const r = await a.run(() => local().registerProfile(p.path));
        if (r) {
          toast(`"${r.name}" is in the profile switcher. Restart ${familyName(p.family)} to see it.`);
          await refresh();
          onDone();
        }
      }}
    >
      {a.busy && <Spinner />} Add to {familyName(p.family)}'s profile switcher
    </button>
  );
}

function TrashSection({ onChanged }: { onChanged: () => void }) {
  const t = useAsync(() => local().trash(), []);
  const a = useAction();
  const [purging, setPurging] = useState<TrashEntry | null>(null);
  const [emptying, setEmptying] = useState(false);
  const items = t.data ?? [];
  if (items.length === 0) return null;
  const total = items.reduce((n, x) => n + (x.size || 0), 0);
  return (
    <section class="block" aria-label="Trash" data-testid="trash">
      <header>
        <h2>Trash</h2>
        <span class="sub">
          {plural(items.length, "folder")}, {bytes(total)}. Restore moves a folder back and lists it in the browser again.
        </span>
        <button class="btn sm ghost danger" style="margin-left:auto" data-testid="empty-trash" disabled={a.busy} onClick={() => setEmptying(true)}>
          Empty trash…
        </button>
      </header>
      <div class="card scroll-x">
        <table class="t stackable">
          <thead>
            <tr>
              <th>Profile</th>
              <th>Browser</th>
              <th>Deleted</th>
              <th>Size</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {items.map((x) => (
              <tr key={x.entry} data-entry={x.entry}>
                <td data-label="Profile">
                  <strong>{x.name}</strong>
                  {x.synced_name && <div class="muted small">Was synced with {x.synced_name}; restoring syncs it again and merges.</div>}
                  <div class="muted small">
                    <Path path={x.path} keep={2} />
                  </div>
                </td>
                <td data-label="Browser">
                  <Chip family={x.family} />
                </td>
                <td data-label="Deleted" style="white-space:nowrap">{x.trashed_at ? new Date(x.trashed_at).toLocaleString() : ""}</td>
                <td data-label="Size" style="white-space:nowrap">{bytes(x.size)}</td>
                <td>
                  <div class="row" style="justify-content:flex-end">
                    <button
                      class="btn sm"
                      data-testid="restore-trash"
                      disabled={a.busy}
                      onClick={async () => {
                        const r = await a.run(() => local().restoreTrash(x.entry));
                        if (r) {
                          toast(
                            `"${r.name}" was restored${r.relinked ? ` and synced with ${r.synced_name} again` : ""}. Restart ${familyName(r.family)} to see it.`,
                          );
                          if (r.link_note) toast(r.link_note, true);
                          t.reload();
                          onChanged();
                        }
                      }}
                    >
                      Restore
                    </button>
                    <button class="btn sm ghost danger" data-testid="purge-trash" disabled={a.busy} onClick={() => setPurging(x)}>
                      Delete permanently…
                    </button>
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {a.error && <ErrorBox error={a.error} what="Could not restore" />}
      {purging && (
        <ConfirmDialog
          title="Delete permanently?"
          confirmLabel="Delete permanently"
          danger
          onClose={() => setPurging(null)}
          onConfirm={async () => {
            await local().purgeTrash(purging.entry);
            toast(`"${purging.name}" was deleted for good.`);
            t.reload();
            onChanged();
          }}
        >
          <p>
            The folder of <strong>{purging.name}</strong> ({bytes(purging.size)}) is removed from this computer. This cannot be undone. A synced copy on the server is not touched.
          </p>
        </ConfirmDialog>
      )}
      {emptying && (
        <ConfirmDialog
          title="Empty the trash?"
          confirmLabel="Empty trash"
          danger
          onClose={() => setEmptying(false)}
          onConfirm={async () => {
            const r = await local().purgeAllTrash();
            toast(`${plural(r.deleted, "folder")} deleted for good (${bytes(r.bytes)}).`);
            if (r.note) toast(r.note, true);
            t.reload();
            onChanged();
          }}
        >
          <p>
            All {plural(items.length, "folder")} in the trash ({bytes(total)}) are removed from this computer. This cannot be undone. Synced copies on the server are not touched.
          </p>
        </ConfirmDialog>
      )}
    </section>
  );
}

function layerFamilies(x: ProfileInfo): string[] {
  return FAMILIES.filter((f) => x.layers?.[f]?.head).map((f) => familyName(f));
}

function LinkDialog({ p, onClose }: { p: LocalProfile; onClose: () => void }) {
  const { data: ov } = useOverview();
  const existing = (ov?.profiles ?? []).filter((x) => !x.deleted_at);
  const empty = !!p.empty;
  const [mode, setMode] = useState<"new" | "existing">(empty ? "existing" : "new");
  const [name, setName] = useState(p.name === "default-release" || p.name === "default" ? "Main profile" : p.name);
  const [to, setTo] = useState(existing[0]?.id ?? "");
  const [intent, setIntent] = useState<"adopt" | "merge">("adopt");
  const a = useAction();
  const run = async () => {
    const r = await a.run((onP) =>
      local().job("link", mode === "new" ? { path: p.path, new_name: name.trim() } : empty ? { path: p.path, to } : { path: p.path, to, intent }, (j: JobState) => onP(j.progress)),
    );
    if (r) {
      await refresh();
      const signIn = ((r.sign_in as string[] | null) ?? []).map((n) => ` ${n}.`).join("");
      toast(
        (empty
          ? `${p.name} was filled from the synced profile and is synced.`
          : r.transfer_pending
            ? `Added ${p.name}. foxsync brings the two together by itself as soon as ${familyName(p.family)} is closed.`
            : r.transferred
              ? `Added ${p.name} and ${r.transferred === "merge" ? "merged it with" : "replaced it by"} the synced profile (a backup was taken first).`
              : `Added ${p.name}. Use Sync now on its page to upload it.`) + signIn,
        false,
        signIn !== "",
      );
      onClose();
      go("/profile/" + r.logical_id);
    }
  };
  const ok = mode === "new" ? name.trim().length > 0 : !!to;
  return (
    <Dialog
      title={`Sync "${p.name}"`}
      onClose={onClose}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            Cancel
          </button>
          <button class="btn primary" disabled={!ok || a.busy} onClick={run}>
            {a.busy && <Spinner />} Sync
          </button>
        </>
      }
    >
      <div class="stack">
        {p.in_use && (
          <Banner level="warn" title="This profile is open right now">
            Syncing does not change it. The first upload reads a safe copy of the files, but changes made while it is open appear in a later upload.
            {isChromiumBrowser(p.family) && ` History is sent only after ${familyName(p.family)} is closed.`}
          </Banner>
        )}
        {isChromiumBrowser(p.family) && <p class="small muted" data-testid="chromium-not-yet">{CHROMIUM_NOT_YET}</p>}
        {empty && (
          <p data-testid="empty-link-note">
            This empty {familyName(p.family)} profile will be filled with the shared part of <strong>{existing.find((x) => x.id === to)?.name ?? "the synced profile"}</strong> (bookmarks, settings, compatible add-ons). History and layout stay per browser.
          </p>
        )}
        {empty && existing.length === 0 && <Banner level="warn" title="No synced profile yet">A never-used profile has nothing to upload. Create a synced profile from a profile you use first, then sync this one with it.</Banner>}
        {!empty && <fieldset style="border:0;padding:0;margin:0">
          <legend class="sr">Synced profile</legend>
          <label class="row">
            <input type="radio" name="mode" checked={mode === "new"} onChange={() => setMode("new")} /> Create a new synced profile
          </label>
          <label class="row">
            <input type="radio" name="mode" checked={mode === "existing"} disabled={existing.length === 0} onChange={() => setMode("existing")} /> Use an existing synced profile
            {existing.length === 0 && <span class="muted small">(none yet)</span>}
          </label>
        </fieldset>}
        {mode === "new" ? (
          <label class="field">
            Name of the synced profile
            <input class="input" value={name} maxLength={100} onInput={(e) => setName((e.target as HTMLInputElement).value)} />
            <div class="hint">Shown on every computer. Pick something you will recognise, like "Work" or "Main profile".</div>
          </label>
        ) : (
          <label class="field">
            Synced profile
            <select class="input" value={to} onChange={(e) => setTo((e.target as HTMLSelectElement).value)}>
              {existing.map((x) => (
                <option key={x.id} value={x.id}>
                  {x.name} ({layerFamilies(x).join(", ") || "no browser yet"})
                </option>
              ))}
            </select>
            <div class="hint">
              {empty
                ? "The parentheses show the browsers this synced profile already exists in. If it has none for " + familyName(p.family) + ", this profile starts with an empty " + familyName(p.family) + " part. A backup is made first and the browser must be closed."
                : "This " + familyName(p.family) + " profile is added to it. If the synced profile already has data, choose below what happens the first time. foxsync takes a backup first and does it by itself as soon as " + familyName(p.family) + " is closed."}
            </div>
          </label>
        )}
        {!empty && mode === "existing" && (
          <fieldset style="border:0;padding:0;margin:0" data-testid="link-intent">
            <legend>If the synced profile already has data</legend>
            <label class="row">
              <input type="radio" name="intent" checked={intent === "adopt"} onChange={() => setIntent("adopt")} /> <span><strong>Use the synced copy</strong> (recommended)</span>
            </label>
            <div class="hint">This profile's bookmarks, settings and add-ons are replaced by the synced profile's. Use this when you are setting up another computer. A backup of the current files is kept.</div>
            <label class="row">
              <input type="radio" name="intent" checked={intent === "merge"} onChange={() => setIntent("merge")} /> <span><strong>Keep both</strong></span>
            </label>
            <div class="hint">Everything from this profile and from the synced profile is combined. When both have a different value for the same thing, one is kept and the other is saved on the Conflicts page.</div>
          </fieldset>
        )}
        <ProgressLines lines={a.progress} />
        {a.error && <ErrorBox error={a.error} what="Could not start syncing" />}
      </div>
    </Dialog>
  );
}
