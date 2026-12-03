import { useState } from "preact/hooks";
import { familyName } from "../format";
import { go, local, refresh, toast, useAsync, useOverview } from "../store";
import type { JobState, LocalProfile } from "../types";
import { Banner, Chip, Dialog, Empty, ErrorBox, Loading, PageHead, Pill, ProgressLines, RefreshBar, Spinner, useAction } from "../ui";
import { DeleteLocalDialog, NewProfileDialog, UnlinkDialog } from "./Manage";

export function LocalProfiles() {
  const lp = useAsync(() => local().localProfiles(), []);
  const [linking, setLinking] = useState<LocalProfile | null>(null);
  const [unlinking, setUnlinking] = useState<LocalProfile | null>(null);
  const [deleting, setDeleting] = useState<LocalProfile | null>(null);
  const [creating, setCreating] = useState(false);
  if (lp.loading && !lp.data) return <Loading what="Looking for Firefox and Waterfox profiles…" />;
  if (lp.error) return <ErrorBox error={lp.error} retry={lp.reload} what="Could not list local profiles" />;
  const ps = lp.data!;
  const roots = [...new Set(ps.map((p) => p.family + "\0" + p.root))];
  return (
    <>
      <PageHead title="This computer" sub="Firefox and Waterfox profiles found here, and which are linked to a synced profile.">
        <button class="btn primary" data-testid="new-profile" onClick={() => setCreating(true)}>
          New empty profile…
        </button>
        <RefreshBar onRefresh={lp.reload} loading={lp.loading} updatedAt={lp.updatedAt} label="Rescan" />
      </PageHead>
      {ps.length === 0 ? (
        <Empty title="No browser profiles found">
          <p>foxsync looked in the usual places for Firefox (including Flatpak and Snap) and Waterfox. Start the browser once so it creates a profile, then rescan.</p>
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
                <span class="sub mono">{root}</span>
              </header>
              <div class="card scroll-x">
                <table class="t stackable">
                  <thead>
                    <tr>
                      <th>Profile</th>
                      <th>State</th>
                      <th>Linked to</th>
                      <th />
                    </tr>
                  </thead>
                  <tbody>
                    {group.map((p) => (
                      <tr key={p.path}>
                        <td data-label="Profile">
                          <strong>{p.name}</strong> {p.default && <Pill level="neutral">Default</Pill>}
                          <div class="muted small mono">{p.path.replace(root, "…")}</div>
                        </td>
                        <td data-label="State">
                          <div class="row" style="gap:6px">
                            {!p.exists && <Pill level="bad">Folder missing</Pill>}
                            {p.in_use && <Pill level="info" title={p.in_use_why}>Open now</Pill>}
                            {p.legacy && <Pill level="neutral" title="Created by an old Waterfox version and unused">Legacy</Pill>}
                            {p.empty && p.exists && <Pill level="neutral" title="Has no preferences or bookmarks: the browser never ran on it">Empty</Pill>}
                            {p.guard && <Pill level="bad">Opened with {familyName(p.guard.seen)}</Pill>}
                            {p.exists && !p.in_use && !p.empty && !p.guard && <Pill level="ok">Closed</Pill>}
                          </div>
                        </td>
                        <td data-label="Linked to">
                          {p.logical_id ? <a href={`#/profile/${p.logical_id}`}>{p.logical_name}</a> : <span class="muted">Not linked</span>}
                        </td>
                        <td>
                          <div class="row" style="gap:6px;justify-content:flex-end">
                            {!p.logical_id ? (
                              <button class="btn sm" disabled={!p.exists || p.empty} onClick={() => setLinking(p)} title={p.empty ? "This profile was never used, so there is nothing to sync" : undefined}>
                                Link…
                              </button>
                            ) : (
                              <button class="btn sm" onClick={() => setUnlinking(p)} title="Stop syncing this browser profile with its synced profile">
                                Unlink…
                              </button>
                            )}
                            <button
                              class="btn sm danger"
                              disabled={!p.exists || !!p.group}
                              onClick={() => setDeleting(p)}
                              title={p.group ? "This profile belongs to a Profile Group: delete it inside the browser (about:profilemanager)" : p.in_use ? "Close the browser first" : "Move this profile to the trash"}
                            >
                              Delete…
                            </button>
                          </div>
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
      {linking && <LinkDialog p={linking} onClose={() => (setLinking(null), lp.reload())} />}
      {creating && <NewProfileDialog onClose={() => (setCreating(false), lp.reload())} />}
      {unlinking && <UnlinkDialog path={unlinking.path} name={unlinking.name} logical={unlinking.logical_name ?? ""} onClose={() => setUnlinking(null)} onDone={lp.reload} />}
      {deleting && <DeleteLocalDialog lp={deleting} onClose={() => setDeleting(null)} onDone={lp.reload} />}
    </>
  );
}

function LinkDialog({ p, onClose }: { p: LocalProfile; onClose: () => void }) {
  const { data: ov } = useOverview();
  const existing = (ov?.profiles ?? []).filter((x) => !x.deleted_at);
  const [mode, setMode] = useState<"new" | "existing">(existing.length === 0 ? "new" : "new");
  const [name, setName] = useState(p.name === "default-release" || p.name === "default" ? "Main profile" : p.name);
  const [to, setTo] = useState(existing[0]?.id ?? "");
  const a = useAction();
  const run = async () => {
    const r = await a.run((onP) =>
      local().job("link", mode === "new" ? { path: p.path, new_name: name.trim() } : { path: p.path, to }, (j: JobState) => onP(j.progress)),
    );
    if (r) {
      await refresh();
      toast(`Linked ${p.name}. Use Sync now on its page to upload it.`);
      onClose();
      go("/profile/" + r.logical_id);
    }
  };
  const ok = mode === "new" ? name.trim().length > 0 : !!to;
  return (
    <Dialog
      title={`Link "${p.name}"`}
      onClose={onClose}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            Cancel
          </button>
          <button class="btn primary" disabled={!ok || a.busy} onClick={run}>
            {a.busy && <Spinner />} Link
          </button>
        </>
      }
    >
      <div class="stack">
        {p.in_use && (
          <Banner level="warn" title="This profile is open right now">
            Linking does not change it. The first upload reads a safe copy of the files, but changes made while it is open appear in a later upload.
          </Banner>
        )}
        <fieldset style="border:0;padding:0;margin:0">
          <legend class="sr">Link target</legend>
          <label class="row">
            <input type="radio" name="mode" checked={mode === "new"} onChange={() => setMode("new")} /> Create a new synced profile
          </label>
          <label class="row">
            <input type="radio" name="mode" checked={mode === "existing"} disabled={existing.length === 0} onChange={() => setMode("existing")} /> Use an existing synced profile
            {existing.length === 0 && <span class="muted small">(none yet)</span>}
          </label>
        </fieldset>
        {mode === "new" ? (
          <label class="field">
            Name of the synced profile
            <input class="input" value={name} maxLength={100} onInput={(e) => setName((e.target as HTMLInputElement).value)} />
            <div class="hint">Shown on every device. Pick something you will recognise, like "Work" or "Main profile".</div>
          </label>
        ) : (
          <label class="field">
            Synced profile
            <select class="input" value={to} onChange={(e) => setTo((e.target as HTMLSelectElement).value)}>
              {existing.map((x) => (
                <option key={x.id} value={x.id}>
                  {x.name}
                </option>
              ))}
            </select>
            <div class="hint">
              This {familyName(p.family)} profile joins it. If the server already has data for it, foxsync asks you to choose how to combine instead of overwriting anything.
            </div>
          </label>
        )}
        <ProgressLines lines={a.progress} />
        {a.error && <ErrorBox error={a.error} what="Could not link" />}
      </div>
    </Dialog>
  );
}
