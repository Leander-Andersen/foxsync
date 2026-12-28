import { useState } from "preact/hooks";
import { CHROMIUM_NOT_YET, familyName, isChromiumBrowser } from "../format";
import { local, refresh, toast, useAsync } from "../store";
import { enqueueAdd } from "../queue";
import { FAMILIES, SINGLE_PROFILE, type Family, type JobState, LocalProfile, NewProfileResult, ProfileInfo } from "../types";
import { Banner, ConfirmDialog, Dialog, ErrorBox, ProgressLines, Spinner, useAction } from "../ui";

// Profile management dialogs of the local GUI. Every one of them has a CLI twin (DESIGN section 20):
// profile create / profile copy / profile delete / link / link --unlink / variant create.

function FamilyChoice({ value, onChange, options = FAMILIES }: { value: Family; onChange: (f: Family) => void; options?: Family[] }) {
  return (
    <fieldset style="border:0;padding:0;margin:0">
      <legend class="field">Browser</legend>
      <div class="row">
        {options.map((f) => (
          <label class="row" key={f}>
            <input type="radio" name="family" checked={value === f} onChange={() => onChange(f)} /> {familyName(f)}
          </label>
        ))}
      </div>
    </fieldset>
  );
}

function RootChoice({ family, root, setRoot }: { family: Family; root: string; setRoot: (r: string) => void }) {
  const roots = useAsync(() => local().profileRoots(), []);
  const list = roots.data?.[family] ?? [];
  if (roots.loading) return null;
  if (list.length === 0)
    return (
      <Banner level="warn" title={`No ${familyName(family)} profile folder found`}>
        Start {familyName(family)} once so it creates its folder, then try again.
      </Banner>
    );
  if (list.length === 1) return <div class="muted small">Goes into <code>{list[0]}</code></div>;
  return (
    <label class="field">
      Profile folder
      <select class="input" value={root || list[0]} onChange={(e) => setRoot((e.target as HTMLSelectElement).value)}>
        {list.map((r) => (
          <option key={r} value={r}>
            {r}
          </option>
        ))}
      </select>
    </label>
  );
}

function Resulting({ r, what }: { r: NewProfileResult; what: string }) {
  return (
    <Banner level="ok" title={`${what}: ${r.name}`}>
      <div>
        {familyName(r.family)} profile folder: <code>{r.path}</code>
      </div>
      {(r.warnings ?? []).map((w) => (
        <div key={w} class="muted small">
          {w}
        </div>
      ))}
    </Banner>
  );
}

/** A new, empty browser profile (CLI: foxsync profile create). */
export function NewProfileDialog({ onClose }: { onClose: () => void }) {
  const [family, setFamily] = useState<Family>("firefox");
  const [name, setName] = useState("");
  const [root, setRoot] = useState("");
  const [done, setDone] = useState<NewProfileResult | null>(null);
  const a = useAction();
  const run = async () => {
    const r = await a.run((onP) => local().createProfile(family, name.trim(), root, (j: JobState) => onP(j.progress)));
    if (r) {
      setDone(r);
      toast(`Created the ${familyName(family)} profile "${r.name}".`);
    }
  };
  return (
    <Dialog
      title="New empty browser profile"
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
            <button class="btn primary" disabled={a.busy || !name.trim()} onClick={run}>
              {a.busy && <Spinner />} Create profile
            </button>
          </>
        )
      }
    >
      <div class="stack">
        <p class="small">
          Creates an empty profile that the browser lists in its profile chooser. The browser fills it the first time you start it. Nothing is synced until you sync it.
        </p>
        <FamilyChoice options={FAMILIES.filter((f) => !SINGLE_PROFILE.includes(f))} value={family} onChange={(f) => (setFamily(f), setRoot(""))} />
        <label class="field">
          Name
          <input class="input" value={name} maxLength={100} onInput={(e) => setName((e.target as HTMLInputElement).value)} placeholder="Work" />
        </label>
        <RootChoice family={family} root={root} setRoot={setRoot} />
        <ProgressLines lines={a.progress} />
        {a.error && <ErrorBox error={a.error} what="Could not create the profile" />}
        {done && <Resulting r={done} what="Created" />}
      </div>
    </Dialog>
  );
}

/** One-time unlinked copy of a synced profile (CLI: foxsync profile copy). */
export function CopyDialog({ p, browsers, onClose }: { p: ProfileInfo; browsers: Family[]; onClose: () => void }) {
  const [family, setFamily] = useState<Family>(browsers[0]!);
  const [name, setName] = useState(p.name + " (copy)");
  const [root, setRoot] = useState("");
  const [done, setDone] = useState<NewProfileResult | null>(null);
  const a = useAction();
  const run = async () => {
    const r = await a.run((onP) => local().copyProfile(p.id, family, name.trim(), root, (j: JobState) => onP(j.progress)));
    if (r) {
      setDone(r);
      toast(`Copied "${p.name}" into the new profile "${r.name}".`);
    }
  };
  return (
    <Dialog
      title={`Copy "${p.name}" into a new profile`}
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
            <button class="btn primary" disabled={a.busy || !name.trim()} onClick={run}>
              {a.busy && <Spinner />} Copy into a new profile
            </button>
          </>
        )
      }
    >
      <div class="stack">
        <p class="small">
          Makes a new browser profile with the shared settings, bookmarks and add-ons of this synced profile, plus the chosen browser's own settings if the server has them. It is a one-time copy:
          the new profile is <strong>not synced</strong>, so later changes never travel in either direction.
        </p>
        <FamilyChoice options={browsers} value={family} onChange={(f) => (setFamily(f), setRoot(""))} />
        <label class="field">
          Name of the new profile
          <input class="input" value={name} maxLength={100} onInput={(e) => setName((e.target as HTMLInputElement).value)} />
        </label>
        <RootChoice family={family} root={root} setRoot={setRoot} />
        <ProgressLines lines={a.progress} />
        {a.error && <ErrorBox error={a.error} what="Could not copy" />}
        {done && <Resulting r={done} what="Copied into" />}
      </div>
    </Dialog>
  );
}

/** "Add to Firefox / Add to Waterfox": the linked variant (CLI: foxsync variant create). Confirming queues the job (queue.ts) and closes at once. */
export function AddToBrowserDialog({ p, family, onClose }: { p: ProfileInfo; family: Family; onClose: () => void }) {
  const other = family === "firefox" ? "Waterfox" : family === "waterfox" ? "Firefox" : "other";
  const run = () => {
    enqueueAdd(p.id, p.name, family);
    onClose();
  };
  return (
    <Dialog
      title={`Add "${p.name}" to ${familyName(family)}`}
      onClose={onClose}
      footer={
        <>
          <button class="btn" onClick={onClose}>
            Cancel
          </button>
          <button class="btn primary" data-testid="add-confirm" onClick={run}>
            Add to {familyName(family)}
          </button>
        </>
      }
    >
      <div class="stack">
        <p>
          Creates a {familyName(family)} profile named "{p.name}" next to your {other} one and syncs both, so they stay together. It does not start the browser. It runs in the background: you can leave
          this dialog and queue more profiles, and the list at the top of the page shows how far each one is.
        </p>
        {isChromiumBrowser(family) && <p class="small muted" data-testid="chromium-not-yet">{CHROMIUM_NOT_YET}</p>}
        <div class="grid cols-2">
          <div class="card pad">
            <h3>Shared by both browsers</h3>
            <p class="small muted">Bookmarks, most settings, user.js, userChrome.css, containers, and add-ons that work in both browsers. A change in one browser reaches the other.</p>
          </div>
          <div class="card pad">
            <h3>Stays with each browser</h3>
            <p class="small muted">History, search engines, window layout, and {familyName(family)}-only or {other}-only settings and add-ons.</p>
          </div>
        </div>
      </div>
    </Dialog>
  );
}

/** Link an existing local profile to this synced profile (CLI: foxsync link <profile> --to <id>). */
export function LinkExistingDialog({ p, onClose }: { p: ProfileInfo; onClose: () => void }) {
  const lp = useAsync(() => local().localProfiles(), []);
  const free = (lp.data ?? []).filter((x) => !x.logical_id && x.exists && !x.legacy);
  const [path, setPath] = useState("");
  const a = useAction();
  const chosen = path || free[0]?.path || "";
  const run = async () => {
    const r = await a.run((onP) => local().job("link", { path: chosen, to: p.id }, (j: JobState) => onP(j.progress)));
    if (r) {
      await refresh();
      const signIn = ((r.sign_in as string[] | null) ?? []).map((n) => ` ${n}.`).join("");
      toast((free.find((x) => x.path === chosen)?.empty ? "Synced, and filled from the synced profile." : "Added. Use Sync now to bring the two together.") + signIn, false, signIn !== "");
      onClose();
    }
  };
  return (
    <Dialog
      title={`Sync a profile of this computer with "${p.name}"`}
      onClose={onClose}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            Cancel
          </button>
          <button class="btn primary" disabled={a.busy || !chosen} onClick={run}>
            {a.busy && <Spinner />} Sync
          </button>
        </>
      }
    >
      <div class="stack">
        {isChromiumBrowser(free.find((x) => x.path === chosen)?.family ?? "") && <p class="small muted" data-testid="chromium-not-yet">{CHROMIUM_NOT_YET}</p>}
        {lp.loading && <Spinner label="Looking" />}
        {lp.data && free.length === 0 && <p>Every browser profile on this computer is already synced.</p>}
        {free.length > 0 && (
          <label class="field">
            Local profile
            <select class="input" value={chosen} onChange={(e) => setPath((e.target as HTMLSelectElement).value)}>
              {free.map((x) => (
                <option key={x.path} value={x.path}>
                  {familyName(x.family)}: {x.name}{x.empty ? " (empty)" : ""}
                </option>
              ))}
            </select>
            <div class="hint">If the server already has data for this profile and the local one has its own, foxsync asks how to combine them; nothing is overwritten silently.</div>
            {free.find((x) => x.path === chosen)?.empty && (
              <p class="small" data-testid="empty-link-note">
                This empty profile will be filled with the shared part of <strong>{p.name}</strong> (bookmarks, settings, compatible add-ons). History and layout stay per browser. A backup is made first and this profile must not be open in the browser.
              </p>
            )}
          </label>
        )}
        <ProgressLines lines={a.progress} />
        {a.error && <ErrorBox error={a.error} what="Could not start syncing" />}
      </div>
    </Dialog>
  );
}

/** Unlink a local profile from its synced profile (CLI: foxsync link <profile> --unlink). */
export function UnlinkDialog({ path, name, logical, onClose, onDone }: { path: string; name: string; logical: string; onClose: () => void; onDone?: () => void }) {
  return (
    <ConfirmDialog
      title={`Stop syncing "${name}"?`}
      confirmLabel="Stop syncing"
      onClose={onClose}
      onConfirm={async () => {
        await local().unlink(path);
        await refresh();
        toast(`"${name}" is no longer synced with "${logical}".`);
        onDone?.();
      }}
    >
      <p>
        "{name}" stops syncing with <strong>{logical}</strong>. The browser profile on this computer and the synced profile on the server both stay exactly as they are. You can sync it again later.
      </p>
      <p class="small muted">
        Folder: <code>{path}</code>
      </p>
    </ConfirmDialog>
  );
}

/** Delete a local profile: the folder moves to foxsync's trash, never removed (CLI: foxsync profile delete). */
export function DeleteLocalDialog({ lp, onClose, onDone }: { lp: LocalProfile; onClose: () => void; onDone?: () => void }) {
  const [alsoServer, setAlsoServer] = useState(false);
  return (
    <ConfirmDialog
      title={`Delete the local profile "${lp.name}"?`}
      confirmLabel="Move to trash and remove"
      danger
      typeToConfirm={lp.name}
      onClose={onClose}
      onConfirm={async () => {
        const r = await local().deleteProfile(lp.path, lp.name, undefined, alsoServer);
        await refresh();
        toast(`"${r.name}" was moved to ${r.trash}.`);
        if (alsoServer && r.server_url) {
          if (!r.server_opened) window.open(r.server_url, "_blank", "noopener");
          toast("Confirm deleting the synced copy on the website: " + r.server_url);
        }
        onDone?.();
      }}
    >
      <div class="stack">
        <p>
          This removes the {familyName(lp.family)} profile <strong>{lp.name}</strong> from the browser's profile list and moves its folder to foxsync's trash. Nothing is erased: <strong>Restore</strong> under Trash on <a href="#/local">This computer</a> brings it back.
        </p>
        <p class="small">
          Folder: <code>{lp.path}</code>
        </p>
        {lp.logical_id && (
          <Banner level="info" title={`It is synced with "${lp.logical_name}"`}>
            It stops being synced. Unless you also delete the synced copy below, the synced profile on the server and your other computers are not touched.
          </Banner>
        )}
        {lp.logical_id && (
          <div data-testid="also-server">
            <label class="row">
              <input type="checkbox" checked={alsoServer} onChange={(e) => setAlsoServer((e.target as HTMLInputElement).checked)} /> Also delete the synced copy from the server
            </label>
            <div class="hint">
              After the local profile is in the trash, the website opens on "{lp.logical_name}" where you confirm with your own login; nothing is deleted on the server until you do. Your other computers then stop syncing their copy and keep it.
            </div>
          </div>
        )}
        <p class="small muted">The browser must be closed. {isChromiumBrowser(lp.family) ? "A copy of its profile list (Local State) is kept next to it." : "A copy of profiles.ini (and of the Profile Groups store, if the browser has one) is kept next to it."}</p>
      </div>
    </ConfirmDialog>
  );
}

