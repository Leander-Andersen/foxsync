import { useState } from "preact/hooks";
import { variantRows } from "../derive";
import { diffLines, hunks, splitLines } from "../diff";
import { clock, familyName, plural, OPEN_APP } from "../format";
import { dayName, timeOfDay } from "../versions";
import { ApiError } from "../backend";
import { resolveWithRetry } from "../resolveRetry";
import { isLocal, local, refresh, toast, useAsync, useOverview } from "../store";
import type { Conflict, ConflictGroup, ConflictRule, JobState, LookView, ValueView } from "../types";
import { Banner, Chip, ConfirmDialog, Empty, ErrorBox, IconChevron, Loading, PageHead, Pill, ProgressLines, Spinner, Time, useAction } from "../ui";

export function Conflicts() {
  return (
    <>
      <PageHead
        title="Conflicts"
        sub="Changes to different things on two computers just combine. When two computers changed the same thing, foxsync decides by a rule (the newest change wins) or asks you, and always saves the other value here."
      />
      {isLocal() ? <LocalConflicts /> : <RemoteConflicts />}
    </>
  );
}

function RemoteConflicts() {
  const { data: ov } = useOverview();
  if (!ov) return null;
  const rows = ov.profiles.filter((p) => !p.deleted_at).flatMap((p) => variantRows(ov, p.id).filter((r) => r.v.conflicts > 0).map((r) => ({ p, r })));
  return (
    <>
      <Banner level="info" title="This website can only count them">
        What differs is encrypted. To look at it and choose, {OPEN_APP} on one of your computers and open Conflicts there.
      </Banner>
      <section class="block">
        {rows.length === 0 ? (
          <Empty title="No conflicts reported">
            <p>
              None of your computers reports an open conflict.
            </p>
          </Empty>
        ) : (
          <div class="card scroll-x">
            <table class="t stackable rows">
              <thead>
                <tr>
                  <th>Profile</th>
                  <th>Computer</th>
                  <th>Browser</th>
                  <th>Conflicts</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {rows.map(({ p, r }) => (
                  <tr key={p.id + r.device.id + r.v.family} class="clickable" data-testid="conflict-row">
                    <td data-label="Profile">
                      <a class="stretch" href={`#/profile/${p.id}`} title="Open this profile">
                        <strong>{p.name}</strong>
                      </a>
                    </td>
                    <td data-label="Computer">{r.device.name}</td>
                    <td data-label="Browser">
                      <Chip family={r.v.family} />
                    </td>
                    <td data-label="Conflicts">
                      <Pill level="bad">{r.v.conflicts}</Pill>
                    </td>
                    <td class="chev-cell">
                      <IconChevron class="chev" />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </>
  );
}

const KIND: Record<string, string> = {
  pref: "Preferences",
  bookmark: "Bookmarks",
  file: "Files",
  "keyed-json": "Containers and handlers",
  extension: "Extensions",
  "extension-file": "Extension files",
  history: "History",
  look: "Look",
};

/** One side of a conflict, with its button. The whole box can be clicked too; the button is what the keyboard uses. */
function ValueBox({ title, v, kind, kept, picked, disabled, onPick, button, testid }: { title: string; v: ValueView; kind: string; kept?: boolean; picked: boolean; disabled: boolean; onPick: () => void; button: string; testid?: string }) {
  return (
    <div
      class={"side-box" + (kept ? " kept" : "") + (disabled ? "" : " pickable") + (picked ? " picked" : "")}
      onClick={(e) => !disabled && !(e.target as Element).closest("button") && onPick()}
    >
      <h4>{title}</h4>
      {picked && <span class="pick-tag">Your pick</span>}
      {!v.present ? (
        <div class="val absent">{kind === "pref" ? "Not set (removed on this side)" : "Removed on this side"}</div>
      ) : kind === "bookmark" ? (
        <div class="val">
          {v.title || "(untitled)"}
          {v.url ? "\n" + v.url : ""}
        </div>
      ) : kind === "file" || kind === "extension-file" || kind === "history" ? (
        <div class="val">{v.mtime ? "A version changed " + clock(v.mtime * 1000) : "A version of it"}</div>
      ) : (
        <div class="val">{v.text}</div>
      )}
      <button class={"btn sm" + (picked ? " primary" : "")} aria-pressed={picked} data-testid={testid} disabled={disabled} title={disabled && !kept ? "This kind of change cannot be put back from here" : undefined} onClick={onPick}>
        {button}
      </button>
    </div>
  );
}

/** Unified line diff of two text files: "-" lines exist only in the kept version, "+" lines only in the saved other side. */
function DiffView({ kept, other }: { kept: string; other: string }) {
  const d = diffLines(splitLines(kept), splitLines(other));
  const hs = hunks(d, 3);
  const changed = d.filter((l) => l.op !== "eq").length;
  return (
    <div class="diff" role="group" aria-label="Differences between the two versions">
      <div class="diff-head muted small">
        <span class="del-tag">-</span> only in the one in use, <span class="add-tag">+</span> only in the other one · {plural(changed, "changed line")}
      </div>
      {changed === 0 ? (
        <div class="diff-empty small">The lines are identical (only line endings or the final newline differ).</div>
      ) : (
        hs.map((h, i) => (
          <div class="hunk" key={i}>
            {i > 0 && <div class="gap" aria-hidden="true">⋯</div>}
            {h.lines.map((l, j) => (
              <div class={"dl " + l.op} key={j}>
                <span class="ln" aria-hidden="true">{l.a || ""}</span>
                <span class="ln" aria-hidden="true">{l.b || ""}</span>
                <span class="sign" aria-label={l.op === "del" ? "only in the one in use" : l.op === "add" ? "only in the other one" : "unchanged"}>{l.op === "del" ? "-" : l.op === "add" ? "+" : " "}</span>
                <span class="tx">{l.text === "" ? " " : l.text}</span>
              </div>
            ))}
          </div>
        ))
      )}
    </div>
  );
}

/** Open browsers that still have to take a resolved conflict: they get it when they close, or now with a restart. */
type Waiting = { lid: string; name: string; who: string[] };

type Pick = "keep_current" | "keep_other";

const PICKS_KEY = "foxsync.picks";
function readPicks(): Map<string, Pick> {
  try {
    const v: unknown = JSON.parse(sessionStorage.getItem(PICKS_KEY) ?? "[]");
    return new Map((Array.isArray(v) ? v : []).filter((x): x is [string, Pick] => typeof x?.[0] === "string" && (x[1] === "keep_current" || x[1] === "keep_other")));
  } catch {
    return new Map(); // storage blocked or not ours
  }
}
function keepPicks(m: Map<string, Pick>) {
  try {
    sessionStorage.setItem(PICKS_KEY, JSON.stringify([...m]));
  } catch {
    // storage blocked: the picks live as long as this page
  }
}

/** The usual settings and files in words; the code stays beside it, small. */
const NAMES: Record<string, string> = {
  "browser.startup.homepage": "Home page",
  "browser.startup.page": "What opens when the browser starts",
  "browser.newtabpage.enabled": "New tab page",
  "browser.tabs.warnOnClose": "Warn when closing several tabs",
  "browser.search.defaultenginename": "Search engine",
  "browser.urlbar.placeholderName": "Search engine",
  "browser.urlbar.placeholderName.private": "Search engine in private windows",
  "browser.download.dir": "Download folder",
  "browser.download.useDownloadDir": "Save downloads without asking",
  "browser.toolbars.bookmarks.visibility": "Bookmarks toolbar",
  "intl.accept_languages": "Preferred languages for pages",
  "signon.rememberSignons": "Ask to save passwords",
  "privacy.donottrackheader.enabled": "Do Not Track",
  "chrome/userChrome.css": "Your own changes to the browser's look (userChrome.css)",
  "chrome/userContent.css": "Your own changes to how pages look (userContent.css)",
  "user.js": "Your own settings file (user.js)",
  "containers.json": "Containers",
  "handlers.json": "Which program opens which file",
};

/** "Work laptop, today 14:29"; "another computer" where the history cannot tell. */
function fromWords(f: Conflict["current_from"]): string {
  if (!f?.by) return "another computer";
  if (!f.when) return f.by;
  return `${f.by}, ${dayName(f.when).replace(/^(Today|Yesterday)$/, (d) => d.toLowerCase())} ${timeOfDay(f.when)}`;
}
/** A choice is keyed by profile and conflict id, so one map holds the picks of every group on the page. */
const pickKey = (pid: string, id: string) => pid + "|" + id;
const needCount = (groups: ConflictGroup[]) => groups.reduce((n, g) => n + g.conflicts.filter((c) => !c.auto).length, 0);

function LocalConflicts() {
  const g = useAsync(() => local().conflicts(), []);
  const [waiting, setWaiting] = useState<Waiting[]>([]);
  // the picks stay until they are applied or cleared, also over a look at another page
  const [picks, setPicksState] = useState<Map<string, Pick>>(readPicks);
  const setPicks = (next: Map<string, Pick> | ((cur: Map<string, Pick>) => Map<string, Pick>)) =>
    setPicksState((cur) => {
      const n = typeof next === "function" ? next(cur) : next;
      keepPicks(n);
      return n;
    });
  const [confirm, setConfirm] = useState(false);
  /** what the page said after the last restart: how many conflicts were still open when it re-read them */
  const [restarted, setRestarted] = useState<{ left: number } | null>(null);
  const a = useAction();
  const done = (w?: Waiting) => {
    if (w && w.who.length) setWaiting((cur) => [...cur.filter((x) => x.lid !== w.lid), w]);
    setRestarted(null);
    g.reload();
    refresh();
  };
  if (g.loading && !g.data) return <Loading what="Decrypting conflicts…" />;
  if (g.error) return <ErrorBox error={g.error} retry={g.reload} what="Could not load conflicts" />;
  const all = g.data!;
  const manual = all.map((grp) => ({ ...grp, conflicts: grp.conflicts.filter((c) => !c.auto) }));
  const looks = manual.flatMap((grp) => grp.conflicts.filter((c) => c.kind === "look").map((c) => ({ grp, c })));
  const groups = manual.map((grp) => ({ ...grp, conflicts: grp.conflicts.filter((c) => c.kind !== "look") })).filter((grp) => grp.conflicts.length > 0);
  const autos = all.map((grp) => ({ ...grp, conflicts: grp.conflicts.filter((c) => c.auto) })).filter((grp) => grp.conflicts.length > 0);
  const needs = groups.reduce((n, x) => n + x.conflicts.length, 0) + looks.length;

  const index = new Map<string, { grp: ConflictGroup; c: Conflict }>();
  for (const grp of all) for (const c of grp.conflicts) index.set(pickKey(grp.profile_id, c.id), { grp, c });
  // picks for entries that are gone (resolved elsewhere meanwhile) do not count
  const live = [...picks.entries()].filter(([k]) => index.has(k));
  const setPick = (pid: string, id: string, p: Pick) =>
    setPicks((cur) => {
      const n = new Map(cur);
      const k = pickKey(pid, id);
      if (n.get(k) === p) n.delete(k);
      else n.set(k, p);
      return n;
    });
  const pickAll = (grp: ConflictGroup, p: Pick) =>
    setPicks((cur) => {
      const n = new Map(cur);
      for (const c of grp.conflicts) if (p === "keep_current" || c.can_swap) n.set(pickKey(grp.profile_id, c.id), p);
      return n;
    });
  const nCur = live.filter(([, p]) => p === "keep_current").length;
  const nOther = live.length - nCur;

  /** Every pick of the page in one go: the existing resolve call, once per profile and layer snapshot, one after the other. */
  const applyAll = async () => {
    const byProfile = new Map<string, Map<string, Conflict[]>>();
    for (const [k] of live) {
      const { grp, c } = index.get(k)!;
      const layers = byProfile.get(grp.profile_id) ?? new Map<string, Conflict[]>();
      const lk = c.layer + "|" + c.snapshot;
      layers.set(lk, [...(layers.get(lk) ?? []), c]);
      byProfile.set(grp.profile_id, layers);
    }
    const waits = new Map<string, Waiting>();
    const left = new Map(picks);
    const out = await a.run(async (onP) => {
      const msgs: string[] = [];
      const problems: string[] = [];
      try {
        for (const [pid, layers] of byProfile) {
          const name = all.find((x) => x.profile_id === pid)?.name ?? pid;
          for (const list of layers.values()) {
            const first = list[0]!;
            const resolve = (snapshot: string, cs: Conflict[]) => {
              const body = { layer: first.layer, snapshot, picks: Object.fromEntries(cs.map((c) => [c.id, picks.get(pickKey(pid, c.id))!])) };
              return local().job("profiles/" + pid + "/conflicts/resolve", body, (j: JobState) => onP([...msgs, `${name}…`, ...j.progress]));
            };
            onP([...msgs, `${name}…`]);
            const isStale = (e: unknown) => e instanceof ApiError && e.code === "stale";
            let out;
            try {
              out = await resolveWithRetry(
                list,
                resolve,
                async () => ((await local().conflicts()).find((x) => x.profile_id === pid)?.conflicts ?? []).filter((c) => c.layer === first.layer),
                isStale,
              );
            } catch (e) {
              if (!isStale(e)) throw e;
              // the head kept moving: the other layers are still done; these picks stay, and are named
              problems.push(`${name}, ${familyName(first.layer)}: not resolved, it kept changing: ${list.map((c) => c.key).join(", ")}`);
              continue;
            }
            for (const c of out.changed) left.delete(pickKey(pid, c.id)); // to be picked again after a look
            if (out.changed.length) problems.push(`${name}, ${familyName(first.layer)}: changed meanwhile, look again: ${out.changed.map((c) => c.key).join(", ")}`);
            const changed = new Set(out.changed.map((c) => c.id));
            const r = out.result;
            if (r === null) {
              for (const c of list) left.delete(pickKey(pid, c.id)); // resolved meanwhile
              if (!changed.size) msgs.push(`${name}, ${familyName(first.layer)}: already resolved elsewhere`);
              continue;
            }
            msgs.push(`${name}, ${familyName(first.layer)}: ${plural(r.resolved, "conflict")} resolved`);
            for (const c of list) left.delete(pickKey(pid, c.id));
            if (r.queued?.length) waits.set(pid, { lid: pid, name, who: r.queued });
          }
        }
      } catch (e) {
        // what went through before the failure is already resolved: say so next to the error
        if (msgs.length) toast(msgs.join(". ") + ". Then it stopped.");
        throw e;
      }
      if (problems.length) {
        // shown in the page's error box, after the other layers are done
        if (msgs.length) toast(msgs.join(". ") + ".");
        throw new Error(problems.join(". "));
      }
      return msgs;
    });
    // a failure part way leaves the choices that were not applied in place; what went through is already resolved
    setPicks(left);
    if (out) toast(out.join(". "));
    setWaiting((cur) => [...cur.filter((x) => !waits.has(x.lid)), ...waits.values()]);
    setRestarted(null);
    g.reload();
    refresh();
  };

  // The restart offer sits at the bottom and only appears once nothing above still needs the user.
  const settled = needs === 0 && live.length === 0;
  const browsers = [...new Set(waiting.flatMap((w) => w.who))];
  const reread = async () => {
    const fresh = await local().conflicts();
    setRestarted({ left: needCount(fresh) });
    g.reload();
    refresh();
  };
  return (
    <div class="stack">
      {a.busy && (
        <div>
          <Spinner /> Working…
          <ProgressLines lines={a.progress} />
        </div>
      )}
      {a.error && <ErrorBox error={a.error} what="Could not apply all choices" />}
      <section class="block" aria-label="Needs you" data-testid="needs-you">
        <header>
          <h2>Needs you</h2>
          <span class="sub">{needs === 0 ? "Nothing" : plural(needs, "conflict")}</span>
        </header>
        {needs === 0 ? (
          <Empty title="Nothing needs you">
            <p>Changes to different things combine on their own. If two computers change the same thing at once, foxsync decides by the rules below and lists it under Resolved automatically.</p>
          </Empty>
        ) : (
          <div class="stack">
            {looks.length > 0 && <LookConflicts items={looks} onDone={done} />}
            {groups.map((grp) => (
              <Group key={grp.profile_id} g={grp} picks={picks} busy={a.busy} onPick={setPick} onPickAll={pickAll} />
            ))}
          </div>
        )}
      </section>
      <section class="block" aria-label="Resolved automatically" data-testid="resolved-auto">
        <header>
          <h2>Resolved automatically</h2>
          <span class="sub">{autos.length === 0 ? "Nothing recent" : plural(autos.reduce((n, x) => n + x.conflicts.length, 0), "decision") + ", kept for 90 days"}</span>
        </header>
        {autos.length === 0 ? (
          <p class="muted small">When two computers change the same thing, the newest change wins and the other value is saved here, so you can swap it back with one click.</p>
        ) : (
          <div class="stack">
            {autos.map((grp) => (
              <Group key={grp.profile_id} g={grp} auto picks={picks} busy={a.busy} onPick={setPick} onPickAll={pickAll} />
            ))}
          </div>
        )}
      </section>
      <RulesPanel />
      {waiting.length > 0 && !settled && (
        <p class="muted small" data-testid="restart-later">
          {browsers.join(" and ")} {browsers.length > 1 ? "are" : "is"} still open. Once every conflict above is resolved, you can restart it from here to load the changes.
        </p>
      )}
      {waiting.length > 0 && settled && <RestartOffer waiting={waiting} browsers={browsers} onDismiss={() => setWaiting([])} onRestarted={(left) => (setWaiting([]), reread().catch(() => setRestarted({ left })))} />}
      {restarted && waiting.length === 0 && (
        <Banner level={restarted.left === 0 ? "ok" : "warn"} title={restarted.left === 0 ? "Done. No conflicts left." : `${plural(restarted.left, "conflict")} still ${restarted.left === 1 ? "needs" : "need"} you`}>
          {restarted.left === 0 ? "The browser was restarted with your choices." : "The browser was restarted with your choices. The conflicts listed above still need a decision."}
        </Banner>
      )}
      {live.length > 0 && (
        <div class="card pad row" style="position:sticky;bottom:0;z-index:5" data-testid="apply-bar">
          <span>
            {plural(live.length, "choice")} picked
            <span class="muted small"> ({nCur > 0 ? `${nCur} stay as in use now` : ""}{nCur > 0 && nOther > 0 ? ", " : ""}{nOther > 0 ? `${nOther} use the other one` : ""})</span>
          </span>
          <span class="right row">
            <button class="btn sm ghost" disabled={a.busy} onClick={() => setPicks(new Map())}>
              Clear picks
            </button>
            <button class="btn sm primary" data-testid="apply-picks" disabled={a.busy} onClick={() => setConfirm(true)}>
              Apply choices ({live.length})
            </button>
          </span>
        </div>
      )}
      {confirm && (
        <ConfirmDialog title={`Apply ${plural(live.length, "choice")}?`} confirmLabel="Apply" onClose={() => setConfirm(false)} onConfirm={() => applyAll()}>
          <ul class="small">
            {nCur > 0 && <li>Keep this ({nCur}): what is in use stays.</li>}
            {nOther > 0 && <li>Use this instead ({nOther}): the other one replaces what is in use, on every computer.</li>}
            <li>Either way the conflict leaves this list, and what was replaced stays in the earlier versions, so you can go back.</li>
            <li>Closed browsers on this computer get it now. Open browsers get it when they close, or when you restart them from here.</li>
          </ul>
        </ConfirmDialog>
      )}
    </div>
  );
}

/** "Restart the browser now": close it cleanly, apply the change, open it again with the same tabs. Shown last, when nothing else needs you. */
function RestartOffer({ waiting, browsers, onDismiss, onRestarted }: { waiting: Waiting[]; browsers: string[]; onDismiss: () => void; onRestarted: (left: number) => void }) {
  const a = useAction();
  const restart = async () => {
    const r = await a.run(async (onP) => {
      for (const w of waiting) await local().job("profiles/" + w.lid + "/restart", {}, (j: JobState) => onP([`${w.name}…`, ...j.progress]));
      return true;
    });
    if (r) onRestarted(0);
  };
  const names = waiting.map((w) => w.name).join(", ");
  const label = browsers.join(" and ") || "the browser";
  return (
    <div data-testid="restart-offer">
      <Banner level="info" title="All conflicts are resolved">
        <p>
          Restart {label} to load the changes ({names}). foxsync closes it, applies your choices and opens it again with the same tabs. If you do not restart, {label} takes them the next time it closes.
        </p>
        <div class="row">
          <button class="btn sm primary" disabled={a.busy} onClick={restart}>
            Restart {label}
          </button>
          <button class="btn sm ghost" disabled={a.busy} onClick={onDismiss}>
            Not now
          </button>
          {a.busy && <Spinner />}
        </div>
        {a.busy && <ProgressLines lines={a.progress} />}
        {a.error && <ErrorBox error={a.error} what="Could not restart the browser" />}
      </Banner>
    </div>
  );
}

function Group({ g, auto, picks, busy, onPick, onPickAll }: { g: ConflictGroup; auto?: boolean; picks: Map<string, Pick>; busy: boolean; onPick: (pid: string, id: string, p: Pick) => void; onPickAll: (g: ConflictGroup, p: Pick) => void }) {
  const kinds = [...new Set(g.conflicts.map((c) => c.kind))];
  const mine = (id: string) => picks.get(pickKey(g.profile_id, id));

  return (
    <section class="card cgroup" aria-label={g.name}>
      <header class="clickable">
        <h2>
          <a class="stretch" href={`#/profile/${g.profile_id}`} title="Open this profile">
            {g.name}
          </a>
        </h2>
        <IconChevron class="chev" />
        <Pill level={auto ? "info" : "bad"}>{plural(g.conflicts.length, auto ? "decision" : "conflict")}</Pill>
        <span class="right row">
          <button class="btn sm" disabled={busy} onClick={() => onPickAll(g, "keep_current")} title={auto ? "Accept the decision of every entry below" : "Pick the current value of every conflict below"}>
            Keep all in use
          </button>
          <button class="btn sm" disabled={busy || !g.conflicts.some((c) => c.can_swap)} onClick={() => onPickAll(g, "keep_other")} title="Pick the other side wherever it can be put back">
            Use all the others
          </button>
        </span>
      </header>
      <p class="small muted" style="padding:0 var(--s4)">
        {auto
          ? "These were decided by the rule shown under each one. The other one is saved: choose it to swap it back, or choose Keep this to clear the line. Then press Apply choices at the bottom of the page."
          : "Choose the one that is right in each. When you are done, press Apply choices once for the whole page."}
      </p>
      {kinds.map((k) => (
        <div key={k}>
          <h3 style="padding:var(--s3) var(--s4) 0;color:var(--muted);font-size:.8rem;text-transform:uppercase;letter-spacing:.04em">{KIND[k] ?? k}</h3>
          {g.conflicts
            .filter((c) => c.kind === k)
            .map((c) => (
              <article class="conflict" key={c.id} aria-label={`${c.kind} ${c.key}`}>
                <div>
                  <div class="row">
                    {NAMES[c.key] ? (
                      <>
                        <strong>{NAMES[c.key]}</strong>
                        <details class="more">
                          <summary>Details</summary>
                          <code class="wrapany">{c.key}</code>
                        </details>
                      </>
                    ) : (
                      <strong class="mono">{c.kind === "bookmark" ? c.current.title || c.other.title || c.key : c.key}</strong>
                    )}
                    {c.layer !== "common" && <Chip family={c.layer} />}
                  </div>
                  <div class="sides">
                    <ValueBox title={`In use now (${fromWords(c.current_from)})`} v={c.current} kind={c.kind} kept picked={mine(c.id) === "keep_current"} disabled={busy} onPick={() => onPick(g.profile_id, c.id, "keep_current")} button="Keep this" testid={auto ? "auto-ok" : "keep-this"} />
                    <ValueBox title={`The other one (${fromWords(c.other_from)})`} v={c.other} kind={c.kind} picked={mine(c.id) === "keep_other"} disabled={busy || !c.can_swap} onPick={() => onPick(g.profile_id, c.id, "keep_other")} button="Use this instead" testid={auto ? "auto-swap" : "use-instead"} />
                  </div>
                  {c.kind === "file" && c.current.body !== undefined && c.other.body !== undefined && <DiffView kept={c.current.body} other={c.other.body} />}
                  {c.note && <p class="muted small">{c.note}</p>}
                  {auto && c.rule && (
                    <p class="muted small" data-testid="auto-rule">
                      Rule: {c.rule}
                      {c.kept_at ? " The one in use changed " + clock(c.kept_at * 1000) + (c.other_at ? ", the other " + clock(c.other_at * 1000) + "." : ".") : ""}
                    </p>
                  )}
                </div>
              </article>
            ))}
        </div>
      ))}
    </section>
  );
}

/** One side of a look conflict: a picker-style tile in the profile's colours plus what it consists of. */
function LookTile({ l, label }: { l?: LookView; label: string }) {
  if (!l) return <div class="look-tile absent">Not set</div>;
  return (
    <div class="look-tile">
      <span class="look-swatch" style={{ background: l.theme_bg || "var(--surface-2)", color: l.theme_fg || "var(--text)" }} aria-hidden="true">
        {l.avatar_image && <img src={l.avatar_image} alt="" />}
      </span>
      <span class="look-meta">
        <strong>{label}</strong>
        <span class="small">Icon: {l.avatar_image ? "custom image" : l.avatar || "none"}</span>
        <span class="small">Theme: {l.theme_name}</span>
        {l.from && <span class="small muted">From {l.from}</span>}
      </span>
    </div>
  );
}

type LookItem = { grp: ConflictGroup; c: Conflict };

/**
 * Look conflicts of every profile in one place (section 45): the picker icon, picker colours and browser theme of
 * two copies that disagreed. Each profile can take either look, and one button gives every profile the look of its
 * Waterfox (or Firefox) copy.
 */
function LookConflicts({ items, onDone }: { items: LookItem[]; onDone: (w?: Waiting) => void }) {
  const a = useAction();
  const [confirm, setConfirm] = useState<null | { picks: { it: LookItem; action: "keep_other" | "keep_current" }[]; title: string }>(null);
  const sideOf = (it: LookItem, fam: string): "keep_other" | "keep_current" | null =>
    it.c.current.look?.family === fam ? "keep_current" : it.c.other.look?.family === fam ? "keep_other" : null;
  const bulk = (fam: "waterfox" | "firefox") => items.map((it) => ({ it, action: sideOf(it, fam) })).filter((x): x is { it: LookItem; action: "keep_other" | "keep_current" } => !!x.action);
  const run = async (picks: { it: LookItem; action: "keep_other" | "keep_current" }[]) => {
    const waits: Waiting[] = [];
    const out = await a.run(async (onP) => {
      const msgs: string[] = [];
      for (const { it, action } of picks) {
        onP([...msgs, `${it.grp.name}…`]);
        const r = await local().job("profiles/" + it.grp.profile_id + "/conflicts/resolve", { layer: it.c.layer, snapshot: it.c.snapshot, ids: [it.c.id], action }, (j: JobState) => onP([...msgs, ...j.progress]));
        msgs.push(`${it.grp.name}: done` + (r.queued?.length ? ` (open browsers take it when they close)` : ""));
        if (r.queued?.length) waits.push({ lid: it.grp.profile_id, name: it.grp.name, who: r.queued });
      }
      return msgs;
    });
    if (out) {
      toast(plural(picks.length, "profile look") + " set");
      if (waits.length === 0) onDone();
      for (const w of waits) onDone(w);
    }
  };
  const wf = bulk("waterfox"), ff = bulk("firefox");
  return (
    <section class="card cgroup" aria-label="Profile look" data-testid="look-conflicts">
      <header>
        <h2>Profile look</h2>
        <Pill level="bad">{plural(items.length, "profile")}</Pill>
        <span class="right row">
          <button class="btn sm" disabled={wf.length === 0 || a.busy} data-testid="look-all-waterfox" onClick={() => setConfirm({ picks: wf, title: `Use the Waterfox look for ${plural(wf.length, "profile")}?` })}>
            Use the Waterfox look for all ({wf.length})
          </button>
          <button class="btn sm" disabled={ff.length === 0 || a.busy} data-testid="look-all-firefox" onClick={() => setConfirm({ picks: ff, title: `Use the Firefox look for ${plural(ff.length, "profile")}?` })}>
            Use the Firefox look for all ({ff.length})
          </button>
        </span>
      </header>
      <p class="small muted" style="padding:0 var(--s4)">
        The icon and colours in the profile picker and the browser theme travel together. These copies had different ones; the first one is in use on every computer now. Pick the right one per profile.
      </p>
      {a.busy && (
        <div style="padding:var(--s3) var(--s4)">
          <Spinner /> Working…
          <ProgressLines lines={a.progress} />
        </div>
      )}
      {a.error && (
        <div style="padding:var(--s3) var(--s4)">
          <ErrorBox error={a.error} what="Could not set the look" />
        </div>
      )}
      {items.map((it) => (
        <article class="conflict look" key={it.c.id} aria-label={`Look of ${it.grp.name}`} data-testid="look-conflict">
          <div>
            <div class="row">
              <strong>{it.grp.name}</strong>
              <span class="muted small">
                found <Time ms={it.c.at * 1000} />
              </span>
            </div>
            <div class="sides">
              <div class="side-box kept">
                <LookTile l={it.c.current.look} label="In use now" />
                <button class="btn sm" disabled={a.busy} onClick={() => setConfirm({ picks: [{ it, action: "keep_current" }], title: `Keep the look in use for ${it.grp.name}?` })}>
                  Keep this look
                </button>
              </div>
              <div class="side-box">
                <LookTile l={it.c.other.look} label="Other copy" />
                <button class="btn sm" disabled={a.busy} onClick={() => setConfirm({ picks: [{ it, action: "keep_other" }], title: `Use the other look for ${it.grp.name}?` })}>
                  Use this look
                </button>
              </div>
            </div>
          </div>
        </article>
      ))}
      {confirm && (
        <ConfirmDialog title={confirm.title} confirmLabel="Set the look" onClose={() => setConfirm(null)} onConfirm={() => run(confirm.picks).then(() => undefined)}>
          <ul class="small">
            <li>Every copy of {confirm.picks.length === 1 ? "this profile" : "these profiles"} in Firefox and Waterfox, on every computer, gets that icon, picker colour and theme.</li>
            <li>Closed browsers on this computer get it now. Open browsers get it when they close.</li>
            <li>A theme that one browser does not have keeps that browser's current theme; the icon and colours still change.</li>
          </ul>
        </ConfirmDialog>
      )}
    </section>
  );
}

/**
 * The rules, per kind (DESIGN section 50): what decides a real conflict, and whether this computer decides it by the
 * rule ("auto") or always asks. The setting is per computer, because the computer that merges decides.
 */
function RulesPanel() {
  const r = useAsync(() => local().conflictRules(), []);
  const a = useAction();
  const set = async (rule: ConflictRule, mode: "auto" | "ask") => {
    const ok = await a.run(async () => {
      await local().setConflictRule(rule.kind, mode);
      return true;
    });
    if (ok) {
      toast(`${rule.title}: ${mode === "ask" ? "you will be asked" : "decided by the rule"}`);
      r.reload();
    }
  };
  return (
    <section class="block" aria-label="How conflicts are decided" data-testid="rules-panel">
      <header>
        <h2>How conflicts are decided</h2>
        <span class="sub">on this computer</span>
      </header>
      <div class="card pad stack">
        <p class="small muted">
          Different changes always combine, with no entry here. Only when two computers changed the very same thing do these rules apply. Choose "Always ask me" for a kind to decide those yourself; foxsync then keeps the newest value meanwhile and lists the conflict under Needs you.
                 </p>
        {r.loading && !r.data && <Loading what="Loading the rules…" />}
        {r.error && <ErrorBox error={r.error} retry={r.reload} what="Could not load the rules" />}
        {a.error && <ErrorBox error={a.error} what="Could not change the rule" />}
        {r.data && (
          <ul class="rules" style="list-style:none;margin:0;padding:0">
            {r.data.map((x) => (
              <li key={x.kind} data-testid={"rule-" + x.kind} style="display:grid;grid-template-columns:1fr auto;gap:var(--s3);padding:var(--s2) 0;border-top:1px solid var(--border)">
                <div>
                  <strong>{x.title}</strong>
                  <div class="small muted">{x.rule}</div>
                </div>
                <label class="small">
                  <select
                    class="input"
                    aria-label={"Mode for " + x.title}
                    data-testid={"rule-mode-" + x.kind}
                    value={x.mode}
                    disabled={a.busy}
                    onChange={(e) => set(x, (e.target as HTMLSelectElement).value as "auto" | "ask")}
                  >
                    <option value="auto">Decide by the rule</option>
                    <option value="ask">Always ask me</option>
                  </select>
                </label>
              </li>
            ))}
          </ul>
        )}
      </div>
    </section>
  );
}
