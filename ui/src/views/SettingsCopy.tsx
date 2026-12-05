import { useState } from "preact/hooks";
import { familyName } from "../format";
import { local, refresh, toast, useAsync } from "../store";
import type { Family, JobState, LocalProfile } from "../types";
import { Banner, Chip, ErrorBox, Loading, PageHead, ProgressLines, Spinner, useAction } from "../ui";

// "Copy settings from a profile" (CLI: foxsync settings-copy, DESIGN section 39). Local app only. The same engine call
// serves the preview (a dry run that changes nothing) and the copy.

type Cat = "layout" | "theme" | "prefs" | "search" | "containers" | "extensions";
interface Change {
  category: Cat;
  kind: "pref" | "file";
  name: string;
  action: string;
}
interface Target {
  path: string;
  family: Family;
  changes: Change[];
  notes?: string[];
  backup?: string;
}
interface CopyResult {
  targets: Target[];
  extensions?: { id: string; name: string; active: boolean }[];
  new_profile?: { path: string; name: string; family: Family };
}

const CATS: { id: Cat; label: string; hint: string }[] = [
  { id: "layout", label: "Layout", hint: "Toolbar and sidebar arrangement, vertical tabs, window and panel sizes." },
  { id: "theme", label: "Theme", hint: "The chrome folder (userChrome.css, userContent.css) and theme settings." },
  { id: "prefs", label: "General settings", hint: "Ordinary preferences, without accounts, ids, timestamps or folder paths." },
  { id: "search", label: "Search engines", hint: "The default engine and custom engines. Only between the same browser." },
  { id: "containers", label: "Containers", hint: "The container names, colours and icons (not what is stored in them)." },
  { id: "extensions", label: "Extension files", hint: "Copies the installed add-ons. The browser asks to enable them at its next start." },
];
const DEFAULT_ON: Cat[] = ["layout", "theme", "prefs", "search", "containers"];

export function SettingsCopy() {
  const lp = useAsync(() => local().localProfiles(), []);
  const [from, setFrom] = useState("");
  const [mode, setMode] = useState<"existing" | "new">("existing");
  const [to, setTo] = useState<string[]>([]);
  const [name, setName] = useState("");
  const [family, setFamily] = useState<Family>("firefox");
  const [cats, setCats] = useState<Cat[]>(DEFAULT_ON);
  const [preview, setPreview] = useState<CopyResult | null>(null);
  const [done, setDone] = useState<CopyResult | null>(null);
  const pv = useAction();
  const ap = useAction();

  if (lp.loading && !lp.data) return <Loading what="Looking for Firefox and Waterfox profiles…" />;
  if (lp.error) return <ErrorBox error={lp.error} retry={lp.reload} what="Could not list local profiles" />;
  const ps = (lp.data ?? []).filter((p) => p.exists && !p.unregistered);
  const src = ps.find((p) => p.path === from);
  const others = ps.filter((p) => p.path !== from);
  const label = (p: LocalProfile) => `${p.name} (${familyName(p.family)})`;
  const nameOf = (path: string) => (ps.find((p) => p.path === path) ? label(ps.find((p) => p.path === path)!) : path);
  const changed = () => (setPreview(null), setDone(null));
  const toggle = <T,>(list: T[], v: T, set: (l: T[]) => void) => (set(list.includes(v) ? list.filter((x) => x !== v) : [...list, v]), changed());
  const body = () => ({ from, to: mode === "existing" ? to : [], new: mode === "new" ? name.trim() : "", family: mode === "new" ? family : "", categories: cats });
  const ready = !!src && cats.length > 0 && (mode === "existing" ? to.length > 0 : name.trim().length > 0);

  const runPreview = async () => {
    setDone(null);
    const r = await pv.run((onP) => local().job<CopyResult>("settings-copy/preview", body(), (j: JobState) => onP(j.progress)));
    if (r) setPreview(r);
  };
  const runApply = async () => {
    const r = await ap.run((onP) => local().job<CopyResult>("settings-copy/apply", body(), (j: JobState) => onP(j.progress)));
    if (r) {
      setDone(r);
      setPreview(null);
      toast("Settings copied.");
      lp.reload();
      refresh();
    }
  };

  return (
    <>
      <PageHead title="Copy settings from a profile" sub="Copy layout, theme and general settings into other profiles, or start a new profile from one. Bookmarks, history, logins, cookies, open tabs and site data are never copied." />
      {ps.length < 2 && mode === "existing" && (
        <Banner level="info" title="Only one profile found">
          Choose "A new profile" below to start a new profile from this one.
        </Banner>
      )}
      <section class="card pad stack" aria-label="Copy from">
        <h2>Copy from</h2>
        <label class="field">
          Source profile
          <select class="input" value={from} data-testid="sc-from" onChange={(e) => (setFrom((e.target as HTMLSelectElement).value), setTo([]), changed())}>
            <option value="">Choose a profile</option>
            {ps.map((p) => (
              <option key={p.path} value={p.path}>
                {label(p)}
              </option>
            ))}
          </select>
        </label>
        {src?.in_use && <Banner level="warn" title={`${src.name} is open in the browser`}>Close it first: the browser rewrites its settings when it exits.</Banner>}
      </section>

      <section class="card pad stack" aria-label="Copy into">
        <h2>Copy into</h2>
        <div class="row">
          <label class="row">
            <input type="radio" name="sc-mode" checked={mode === "existing"} onChange={() => (setMode("existing"), changed())} data-testid="sc-mode-existing" /> Existing profiles
          </label>
          <label class="row">
            <input type="radio" name="sc-mode" checked={mode === "new"} onChange={() => (setMode("new"), changed())} data-testid="sc-mode-new" /> A new profile
          </label>
        </div>
        {mode === "existing" ? (
          others.length === 0 ? (
            <p class="muted small">There is no other profile on this computer.</p>
          ) : (
            <div class="stack">
              {others.map((p) => (
                <label class="row" key={p.path}>
                  <input type="checkbox" checked={to.includes(p.path)} onChange={() => toggle(to, p.path, setTo)} data-testid="sc-to" /> {p.name} <Chip family={p.family} />
                  {p.in_use && <span class="muted small">open in the browser, close it first</span>}
                </label>
              ))}
            </div>
          )
        ) : (
          <div class="stack">
            <label class="field">
              Name of the new profile
              <input class="input" value={name} maxLength={100} data-testid="sc-name" onInput={(e) => (setName((e.target as HTMLInputElement).value), changed())} />
            </label>
            <fieldset style="border:0;padding:0;margin:0">
              <legend class="field">Browser</legend>
              <div class="row">
                {(["firefox", "waterfox"] as const).map((f) => (
                  <label class="row" key={f}>
                    <input type="radio" name="sc-family" checked={family === f} onChange={() => (setFamily(f), changed())} /> {familyName(f)}
                  </label>
                ))}
              </div>
            </fieldset>
          </div>
        )}
      </section>

      <section class="card pad stack" aria-label="What to copy">
        <h2>What to copy</h2>
        {CATS.map((c) => (
          <label class="row" key={c.id} style="align-items:flex-start">
            <input type="checkbox" checked={cats.includes(c.id)} onChange={() => toggle(cats, c.id, setCats)} data-testid={`sc-cat-${c.id}`} />
            <span>
              <strong>{c.label}</strong>
              <br />
              <span class="muted small">{c.hint}</span>
            </span>
          </label>
        ))}
      </section>

      <div class="row" style="margin-top:var(--s4)">
        <button class="btn" disabled={!ready || pv.busy || ap.busy} onClick={runPreview} data-testid="sc-preview">
          {pv.busy && <Spinner />} Preview changes
        </button>
        <button class="btn primary" disabled={!preview || ap.busy || pv.busy} onClick={runApply} data-testid="sc-apply">
          {ap.busy && <Spinner />} Copy settings
        </button>
      </div>
      <ProgressLines lines={ap.busy ? ap.progress : pv.progress} />
      {pv.error && <ErrorBox error={pv.error} what="Could not check what would change" />}
      {ap.error && <ErrorBox error={ap.error} what="Could not copy the settings" />}

      {preview && (
        <section class="stack" style="margin-top:var(--s4)" aria-label="Preview" data-testid="sc-preview-panel">
          <h2>Preview: nothing has changed yet</h2>
          <Results r={preview} nameOf={nameOf} />
        </section>
      )}
      {done && (
        <section class="stack" style="margin-top:var(--s4)" aria-label="Result" data-testid="sc-result">
          <h2>Done</h2>
          {done.new_profile && (
            <Banner level="ok" title={`Created the ${familyName(done.new_profile.family)} profile "${done.new_profile.name}"`}>
              <code>{done.new_profile.path}</code>
            </Banner>
          )}
          <Results r={done} nameOf={nameOf} />
          <p class="small muted">The changed profiles sync as usual. To undo, close the browser and copy the files from the backup folder back into the profile.</p>
        </section>
      )}
    </>
  );
}

function Results({ r, nameOf }: { r: CopyResult; nameOf: (p: string) => string }) {
  return (
    <>
      {r.targets.map((t, i) => {
        const by = new Map<string, number>();
        t.changes.forEach((c) => by.set(c.category, (by.get(c.category) ?? 0) + 1));
        const title = t.path === "" || r.new_profile ? (r.new_profile?.name ?? "The new profile") : nameOf(t.path);
        return (
          <div class="card pad stack" key={t.path || i} data-testid="sc-target">
            <h3>{title}</h3>
            {t.changes.length === 0 ? (
              <p class="muted">Nothing to change: it already has these settings.</p>
            ) : (
              <>
                <p class="small">
                  {t.changes.length} change{t.changes.length === 1 ? "" : "s"}: {[...by].map(([c, n]) => `${CATS.find((x) => x.id === c)?.label ?? c} ${n}`).join(", ")}
                </p>
                <details>
                  <summary>Show every file and setting</summary>
                  <table class="t">
                    <thead>
                      <tr>
                        <th>What</th>
                        <th>Name</th>
                        <th>Action</th>
                      </tr>
                    </thead>
                    <tbody>
                      {t.changes.map((c) => (
                        <tr key={c.kind + c.name}>
                          <td>{c.kind === "pref" ? "Setting" : "File"}</td>
                          <td class="k">{c.name}</td>
                          <td>{c.action}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </details>
              </>
            )}
            {(t.notes ?? []).map((n) => (
              <p class="small muted" key={n}>
                {n}
              </p>
            ))}
            {t.backup && (
              <p class="small" data-testid="sc-backup">
                Previous files saved in <code>{t.backup}</code>
              </p>
            )}
          </div>
        );
      })}
      {(r.extensions ?? []).length > 0 && (
        <p class="small muted">Extensions in the source profile: {r.extensions!.map((x) => x.name || x.id).join(", ")}.</p>
      )}
    </>
  );
}
