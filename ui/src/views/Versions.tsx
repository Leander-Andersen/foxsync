// "Earlier versions" of a profile: one list by day, and one button to bring a version back (DESIGN section 43).
import { useEffect, useState } from "preact/hooks";
import { bytes, familyName, shortId } from "../format";
import { backend, isLocal, local, refresh, toast, useAsync } from "../store";
import type { JobState, Layer, ProfileInfo, Snapshot } from "../types";
import { LAYERS } from "../types";
import { Banner, Dialog, ErrorBox, Loading, Pill, ProgressLines, Spinner, useAction } from "../ui";
import { dayName, partsAt, timeOfDay, versions, type LayerPages, type Version } from "../versions";
import { HoldDialog } from "./HoldDialog";

const when = (ms: number) => `${dayName(ms).replace(/^(Today|Yesterday)$/, (d) => d.toLowerCase())} at ${timeOfDay(ms)}`;
const partName = (l: Layer) => (l === "common" ? "Shared by all browsers" : l === "mapped" ? "Shared by some browsers" : "Only " + familyName(l));

export function Versions({ p, onLook }: { p: ProfileInfo; onLook: (layer: Layer, snapshot: string) => void }) {
  const layers = LAYERS.filter((l) => p.layers[l]?.head);
  const [pages, setPages] = useState<Partial<Record<Layer, LayerPages & { before: string | null }>>>({});
  const [back, setBack] = useState<Version | null>(null);
  const [here, setHere] = useState<Version | null>(null);
  const a = useAction();
  const load = async (older: boolean) => {
    await a.run(async () => {
      const next = older ? { ...pages } : ({} as typeof pages);
      await Promise.all(
        layers.map(async (l) => {
          const have = next[l];
          if (older && !have?.more) return;
          const page = await backend.history(p.id, l, older ? (have!.before ?? undefined) : undefined);
          next[l] = { items: [...(have?.items ?? []), ...page.snapshots], more: !!page.next_before, before: page.next_before };
        }),
      );
      setPages(next);
    });
  };
  // again whenever a newer version was saved
  useEffect(() => {
    void load(false);
  }, [p.id, layers.map((l) => p.layers[l]?.head).join()]);
  if (layers.length === 0) return null;
  const { list, more } = versions(pages);
  const days: [string, Version[]][] = [];
  for (const v of list) {
    const d = dayName(v.at);
    if (days[days.length - 1]?.[0] === d) days[days.length - 1]![1].push(v);
    else days.push([d, [v]]);
  }
  return (
    <section class="block" aria-label="Earlier versions">
      <header>
        <h2>Earlier versions</h2>
        <span class="sub">Newest first. Nothing in this list is changed by bringing one back.</span>
      </header>
      <div class="card">
        {a.error && <ErrorBox error={a.error} retry={() => load(false)} what="Could not load the earlier versions" />}
        {!list.length && a.busy && <Loading what="Loading…" />}
        {days.map(([day, vs]) => (
          <div class="vday" key={day}>
            <h3>{day}</h3>
            <ol class="vlist" aria-label={day}>
              {vs.map((v) => {
                const current = v === list[0];
                return (
                  <li key={v.parts[0]!.s.id} data-testid="version">
                    <div class="vline">
                      <span class="num">{timeOfDay(v.at)}</span>
                      <span class="vby">saved by {v.device}</span>
                      {current && <Pill level="ok">Current</Pill>}
                      {!current && (
                        <button class="btn sm right" data-testid="bring-back" onClick={() => setBack(v)}>
                          Bring this version back
                        </button>
                      )}
                    </div>
                    <details class="more">
                      <summary>Details</summary>
                      <ul class="plain">
                        {v.parts.map(({ layer, s }) => (
                          <li key={s.id}>
                            {partName(layer)} · <code>{shortId(s.id)}</code> · {bytes(s.size)}
                            {s.merge_parent_id ? " · put together from two computers" : ""}
                            {isLocal() && (
                              <button class="btn sm ghost" onClick={() => onLook(layer, s.id)}>
                                Look inside
                              </button>
                            )}
                          </li>
                        ))}
                      </ul>
                      {isLocal() && !current && (
                        <button class="btn sm" data-testid="bring-back-here" onClick={() => setHere(v)}>
                          Try it on this computer only…
                        </button>
                      )}
                    </details>
                  </li>
                );
              })}
            </ol>
          </div>
        ))}
        {more && (
          <div style="padding:var(--s3) var(--s4)">
            <button class="btn" disabled={a.busy} onClick={() => load(true)}>
              {a.busy && <Spinner />} Older versions
            </button>
          </div>
        )}
      </div>
      {back && <BringBack p={p} v={back} pages={pages} onClose={() => setBack(null)} />}
      {here && <Here p={p} v={here} pages={pages} onClose={() => setHere(null)} />}
    </section>
  );
}

/** What "as it was then" means when the parts of a profile were saved at different times. */
function Moment({ v, pages }: { v: Version; pages: Partial<Record<Layer, LayerPages>> }) {
  const { parts, kept } = partsAt(pages, v.at);
  const older = parts.filter((x) => !v.parts.some((y) => y.s.id === x.s.id));
  return (
    <>
      {older.length > 0 && (
        <p class="small muted" data-testid="other-times">
          Not everything in a profile is saved at the same moment. The rest goes back to how it was saved last before then
          {older.map((x) => ` (${x.layer === "common" ? "the shared part" : "the " + familyName(x.layer) + " part"}: ${when(x.s.created_at)})`).join("")}. foxsync keeps fewer old versions the older they get, so that can be a while before.
        </p>
      )}
      {kept.length > 0 && (
        <p class="small muted" data-testid="kept-parts">
          Nothing of the {kept.map((l) => (l === "common" ? "shared" : familyName(l))).join(" and ")} part was saved yet at that time, so it stays as it is now.
        </p>
      )}
    </>
  );
}

function BringBack({ p, v, pages, onClose }: { p: ProfileInfo; v: Version; pages: Partial<Record<Layer, LayerPages>>; onClose: () => void }) {
  const [lines, setLines] = useState<string[]>([]);
  if (!isLocal())
    return (
      <Dialog
        title="Bring this version back"
        onClose={onClose}
        footer={
          <button class="btn" onClick={onClose}>
            Close
          </button>
        }
      >
        <p>
          This website cannot read your profiles, so it cannot do this. Open foxsync on one of your computers, open <strong>{p.name}</strong>, and choose <strong>Bring this version back</strong> on the version saved {when(v.at)} by {v.device}.
        </p>
      </Dialog>
    );
  return (
    <HoldDialog
      title="Bring this version back?"
      label="Bring it back"
      busyLabel="Bringing it back…"
      onClose={onClose}
      onConfirm={async () => {
        const r = await local().job<{ waiting?: boolean }>("bring-back", { profile: p.id, at: v.at }, (j: JobState) => setLines(j.progress));
        await refresh();
        toast(r.waiting ? "Brought back. This computer uses it when the browser is closed." : "Brought back. Your other computers get it on their next sync.");
      }}
    >
      <p>
        All your computers get <strong>{p.name}</strong> as it was {when(v.at)}. What you have now is kept in the list, so you can go back. A computer with the browser open gets it when the browser closes.
      </p>
      <Moment v={v} pages={pages} />
      <ProgressLines lines={lines} />
    </HoldDialog>
  );
}

/** The files of this computer only; the next sync then sends what was brought back to the others. */
function Here({ p, v, pages, onClose }: { p: ProfileInfo; v: Version; pages: Partial<Record<Layer, LayerPages>>; onClose: () => void }) {
  const maps = useAsync(() => local().localOverviewExtras(), []);
  // the browser may be closed while the dialog is open: ask again
  useEffect(() => {
    const t = setInterval(() => maps.reload(), 2000);
    return () => clearInterval(t);
  }, []);
  const [path, setPath] = useState("");
  const [lines, setLines] = useState<string[]>([]);
  const [wasOpen, setWasOpen] = useState(false);
  const cand = (maps.data?.local ?? []).filter((m) => m.logical_id === p.id);
  const chosen = path || (cand.length === 1 ? cand[0]!.path : "");
  const target = cand.find((m) => m.path === chosen);
  useEffect(() => {
    if (target?.in_use) setWasOpen(true);
  }, [!!target?.in_use]);
  const parts: { layer: Layer; s: Snapshot }[] = partsAt(pages, v.at).parts.filter((x) => x.layer === "common" || x.layer === target?.family);
  return (
    <HoldDialog
      title="Try this version on this computer only"
      label="Bring it back here"
      busyLabel="Bringing it back…"
      ready={!!target && !target.in_use && parts.length > 0}
      onClose={onClose}
      onConfirm={async () => {
        const kept: string[] = [];
        for (const x of parts) {
          const r = await local().job("profiles/" + p.id + "/restore", { path: chosen, snapshot: x.s.id, confirm: x.s.id }, (j: JobState) => setLines(j.progress));
          kept.push(...((r.kept as string[] | null) ?? []));
        }
        await refresh();
        toast("Brought back here. The files from before are saved as a backup." + (kept.length ? ` Kept as they are on this computer: ${kept.join(", ")}.` : ""));
      }}
    >
      <p>
        The profile on this computer is set to how <strong>{p.name}</strong> was {when(v.at)}. The files it has now are saved as a backup first. At the next sync your other computers get it too.
      </p>
      <Moment v={v} pages={pages} />
      {maps.loading && !maps.data && <Loading />}
      {maps.data && cand.length === 0 && <Banner level="warn" title="Nothing to bring it into">This computer has no browser profile for "{p.name}".</Banner>}
      {cand.length > 1 && (
        <label class="field">
          Browser profile
          <select class="input" value={chosen} onChange={(e) => setPath((e.target as HTMLSelectElement).value)}>
            <option value="">Choose…</option>
            {cand.map((m) => (
              <option key={m.path} value={m.path}>
                {familyName(m.family)}: {m.local_name}
              </option>
            ))}
          </select>
        </label>
      )}
      {target?.in_use && <Banner level="warn" title={`${familyName(target.family)} is open`}>Close it; foxsync never changes a profile while its browser runs.</Banner>}
      {wasOpen && target && !target.in_use && (
        <p role="status" data-testid="browser-closed">
          {familyName(target.family)} is closed now.
        </p>
      )}
      <ProgressLines lines={lines} />
    </HoldDialog>
  );
}
