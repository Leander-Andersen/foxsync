import { useState } from "preact/hooks";
import { liveDevices, variantRows } from "../derive";
import { diffLines, hunks, splitLines } from "../diff";
import { absTime, bytes, familyName, plural } from "../format";
import { backend, isLocal, local, refresh, toast, useAsync, useOverview } from "../store";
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
      <Banner level="info" title="The web app only sees counts">
        Conflict values (preferences, bookmark titles, file names) are encrypted. To review and resolve them, run <code>foxsync ui</code> on one of your computers and open Conflicts there.
      </Banner>
      <section class="block">
        {rows.length === 0 ? (
          <Empty title="No conflicts reported">
            <p>
              None of the {plural(liveDevices(ov).length, "device")} reports an open conflict. {backend.mode === "remote" && "Devices report after each sync."}
            </p>
          </Empty>
        ) : (
          <div class="card scroll-x">
            <table class="t stackable rows">
              <thead>
                <tr>
                  <th>Profile</th>
                  <th>Device</th>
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

/**
 * One side of a conflict. Clicking it picks that side (shown as "Your pick"); the picks of a profile are applied together
 * with "Apply choices". Keyboard: Tab to it, Enter or Space.
 */
function ValueBox({ title, v, kind, kept, picked, disabled, onPick }: { title: string; v: ValueView; kind: string; kept?: boolean; picked?: boolean; disabled?: boolean; onPick?: () => void }) {
  const pickable = !!onPick && !disabled;
  return (
    <div
      class={"side-box" + (kept ? " kept" : "") + (pickable ? " pickable" : "") + (picked ? " picked" : "")}
      role={onPick ? "button" : undefined}
      tabIndex={pickable ? 0 : undefined}
      aria-pressed={onPick ? !!picked : undefined}
      aria-disabled={onPick && disabled ? true : undefined}
      title={onPick ? (disabled ? "This kind of change cannot be put back from here" : picked ? "Picked: click again to unpick" : "Click to pick this side") : undefined}
      onClick={pickable ? onPick : undefined}
      onKeyDown={pickable ? (e) => (e.key === "Enter" || e.key === " ") && (e.preventDefault(), onPick!()) : undefined}
    >
      <h4>
        {title}
        {picked && <span class="pick-tag">Your pick</span>}
      </h4>
      {!v.present ? (
        <div class="val absent">{kind === "pref" ? "Not set (removed on this side)" : "Removed on this side"}</div>
      ) : kind === "bookmark" ? (
        <div class="val">
          {v.title || "(untitled)"}
          {v.url ? "\n" + v.url : ""}
        </div>
      ) : kind === "file" || kind === "extension-file" || kind === "history" ? (
        <div class="val">
          {v.size !== undefined ? bytes(v.size) : "present"}
          {v.mtime ? "\nchanged " + absTime(v.mtime * 1000) : ""}
          {v.content_id ? "\ncontent id " + v.content_id : ""}
        </div>
      ) : (
        <div class="val">{v.text}</div>
      )}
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
        <span class="del-tag">-</span> only in the kept version, <span class="add-tag">+</span> only in the other side · {plural(changed, "changed line")}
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
                <span class="sign" aria-label={l.op === "del" ? "kept version only" : l.op === "add" ? "other side only" : "unchanged"}>{l.op === "del" ? "-" : l.op === "add" ? "+" : " "}</span>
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

function LocalConflicts() {
  const g = useAsync(() => local().conflicts(), []);
  const { data: ov } = useOverview();
  const [waiting, setWaiting] = useState<Waiting[]>([]);
  const done = (w?: Waiting) => {
    if (w && w.who.length) setWaiting((cur) => [...cur.filter((x) => x.lid !== w.lid), w]);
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
  return (
    <div class="stack">
      {waiting.map((w) => (
        <RestartOffer key={w.lid} w={w} onGone={() => setWaiting((cur) => cur.filter((x) => x.lid !== w.lid))} />
      ))}
      <section class="block" aria-label="Needs you" data-testid="needs-you">
        <header>
          <h2>Needs you</h2>
          <span class="sub">{groups.length === 0 && looks.length === 0 ? "Nothing" : plural(groups.reduce((n, x) => n + x.conflicts.length, 0) + looks.length, "conflict")}</span>
        </header>
        {groups.length === 0 && looks.length === 0 ? (
          <Empty title="Nothing needs you">
            <p>Changes to different things combine on their own. If two computers change the same thing at once, foxsync decides by the rules below and lists it under Resolved automatically{ov ? "" : ""}.</p>
          </Empty>
        ) : (
          <div class="stack">
            {looks.length > 0 && <LookConflicts items={looks} onDone={done} />}
            {groups.map((grp) => (
              <Group key={grp.profile_id} g={grp} onDone={done} />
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
              <Group key={grp.profile_id} g={grp} auto onDone={done} />
            ))}
          </div>
        )}
      </section>
      <RulesPanel />
    </div>
  );
}

/** "Restart the browser now": close it cleanly, apply the change, open it again with the same tabs. */
function RestartOffer({ w, onGone }: { w: Waiting; onGone: () => void }) {
  const a = useAction();
  const restart = async () => {
    const r = await a.run((onP) => local().job("profiles/" + w.lid + "/restart", {}, (j: JobState) => onP(j.progress)));
    if (r) {
      toast(`${w.name}: the browser was restarted with the change`);
      onGone();
    }
  };
  return (
    <div data-testid="restart-offer">
      <Banner level="info" title={`${w.name} is open in ${w.who.join(", ")}`}>
        <p>The browser takes your choice when it closes. Restart it now to get it straight away: foxsync closes it, applies the change and opens it again with the same tabs.</p>
        <div class="row">
          <button class="btn sm primary" disabled={a.busy} onClick={restart}>
            Restart the browser now
          </button>
          <button class="btn sm ghost" disabled={a.busy} onClick={onGone}>
            Later
          </button>
          {a.busy && <Spinner />}
        </div>
        {a.busy && <ProgressLines lines={a.progress} />}
        {a.error && <ErrorBox error={a.error} what="Could not restart the browser" />}
      </Banner>
    </div>
  );
}

type Pick = "keep_current" | "keep_other";

function Group({ g, auto, onDone }: { g: ConflictGroup; auto?: boolean; onDone: (w?: Waiting) => void }) {
  const [picks, setPicks] = useState<Map<string, Pick>>(new Map());
  const [confirm, setConfirm] = useState<null | { picks: Map<string, Pick>; title: string }>(null);
  const a = useAction();
  const byId = new Map(g.conflicts.map((c) => [c.id, c]));
  const kinds = [...new Set(g.conflicts.map((c) => c.kind))];
  const pick = (id: string, p: Pick) =>
    setPicks((cur) => {
      const n = new Map(cur);
      if (n.get(id) === p) n.delete(id);
      else n.set(id, p);
      return n;
    });
  const all = (p: Pick) => setPicks(new Map(g.conflicts.filter((c) => p === "keep_current" || c.can_swap).map((c) => [c.id, p])));
  const count = (m: Map<string, Pick>, p: Pick) => [...m.values()].filter((x) => x === p).length;

  const resolve = async (chosen: Map<string, Pick>) => {
    // one request per (layer, snapshot): each layer has its own history; mixed choices go in one commit
    const by = new Map<string, Conflict[]>();
    for (const id of chosen.keys()) {
      const c = byId.get(id);
      if (!c) continue;
      const k = c.layer + "|" + c.snapshot;
      by.set(k, [...(by.get(k) ?? []), c]);
    }
    const queued = new Set<string>();
    const out = await a.run(async (onP) => {
      const msgs: string[] = [];
      for (const list of by.values()) {
        const first = list[0]!;
        const body = { layer: first.layer, snapshot: first.snapshot, picks: Object.fromEntries(list.map((c) => [c.id, chosen.get(c.id)!])) };
        const r = await local().job("profiles/" + g.profile_id + "/conflicts/resolve", body, (j: JobState) => onP([...msgs, ...j.progress]));
        msgs.push(`${familyName(first.layer)}: ${plural(r.resolved, "conflict")} resolved`);
        for (const q of r.queued ?? []) queued.add(q);
        if (r.applied_to?.length) msgs.push(`Applied to ${r.applied_to.join(", ")}`);
      }
      return msgs;
    });
    if (out) {
      toast(out.join(". "));
      setPicks(new Map());
      onDone({ lid: g.profile_id, name: g.name, who: [...queued] });
    }
  };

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
          <button class="btn sm" disabled={a.busy} onClick={() => all("keep_current")} title={auto ? "Accept the decision of every entry below" : "Pick the current value of every conflict below"}>
            {auto ? "Pick kept for all" : "Pick current for all"}
          </button>
          <button class="btn sm" disabled={a.busy || !g.conflicts.some((c) => c.can_swap)} onClick={() => all("keep_other")} title="Pick the other side wherever it can be put back">
            Pick other side for all
          </button>
          <button
            class="btn sm primary"
            data-testid="apply-picks"
            disabled={picks.size === 0 || a.busy}
            onClick={() => setConfirm({ picks: new Map(picks), title: `Apply ${plural(picks.size, "choice")} for ${g.name}?` })}
          >
            Apply choices ({picks.size})
          </button>
        </span>
      </header>
      <p class="small muted" style="padding:0 var(--s4)">
        {auto
          ? "These were decided by the rule shown under each one. The value that lost is saved: swap it back with one click, or press OK to clear the entry."
          : "Click the side that is right, then Apply choices. Or use the buttons under a conflict to decide it on its own."}
      </p>
      {a.busy && (
        <div style="padding:var(--s3) var(--s4)">
          <Spinner /> Working…
          <ProgressLines lines={a.progress} />
        </div>
      )}
      {a.error && (
        <div style="padding:var(--s3) var(--s4)">
          <ErrorBox error={a.error} what="Could not resolve" />
        </div>
      )}
      {kinds.map((k) => (
        <div key={k}>
          <h3 style="padding:var(--s3) var(--s4) 0;color:var(--muted);font-size:.8rem;text-transform:uppercase;letter-spacing:.04em">{KIND[k] ?? k}</h3>
          {g.conflicts
            .filter((c) => c.kind === k)
            .map((c) => (
              <article class="conflict" key={c.id} aria-label={`${c.kind} ${c.key}`}>
                <div>
                  <div class="row">
                    <strong class="mono">{c.kind === "bookmark" ? c.current.title || c.other.title || c.key : c.key}</strong>
                    <Chip family={c.layer} />
                    <span class="muted small">
                      merged <Time ms={c.at * 1000} />
                    </span>
                  </div>
                  <div class="sides">
                    <ValueBox title={auto ? "Kept (in use)" : "Current (in use)"} v={c.current} kind={c.kind} kept picked={picks.get(c.id) === "keep_current"} disabled={a.busy} onPick={() => pick(c.id, "keep_current")} />
                    <ValueBox title={auto ? "Other side (saved)" : "Other side"} v={c.other} kind={c.kind} picked={picks.get(c.id) === "keep_other"} disabled={a.busy || !c.can_swap} onPick={() => pick(c.id, "keep_other")} />
                  </div>
                  {c.kind === "file" && c.current.body !== undefined && c.other.body !== undefined && <DiffView kept={c.current.body} other={c.other.body} />}
                  {c.note && <p class="muted small">{c.note}</p>}
                  {auto && c.rule && (
                    <p class="muted small" data-testid="auto-rule">
                      Rule: {c.rule}
                      {c.kept_at ? " The kept value changed " + absTime(c.kept_at * 1000) + (c.other_at ? ", the other " + absTime(c.other_at * 1000) + "." : ".") : ""}
                    </p>
                  )}
                  <div class="row">
                    <button class="btn sm" data-testid={auto ? "auto-ok" : undefined} disabled={a.busy} onClick={() => setConfirm({ picks: new Map([[c.id, "keep_current"]]), title: auto ? "Clear this entry?" : "Keep the current value?" })}>
                      {auto ? "OK" : "Keep current"}
                    </button>
                    <button class="btn sm" data-testid={auto ? "auto-swap" : undefined} disabled={!c.can_swap || a.busy} onClick={() => setConfirm({ picks: new Map([[c.id, "keep_other"]]), title: auto ? "Swap to the other side?" : "Use the other side?" })}>
                      {auto ? "Swap to the other side" : "Use other side"}
                    </button>
                  </div>
                </div>
              </article>
            ))}
        </div>
      ))}
      {confirm && (
        <ConfirmDialog title={confirm.title} confirmLabel="Apply" onClose={() => setConfirm(null)} onConfirm={() => resolve(confirm.picks).then(() => undefined)}>
          <ul class="small">
            {count(confirm.picks, "keep_current") > 0 && <li>Keep current ({count(confirm.picks, "keep_current")}): the value in use stays.</li>}
            {count(confirm.picks, "keep_other") > 0 && <li>Use other side ({count(confirm.picks, "keep_other")}): the other value replaces the one in use on every computer.</li>}
            <li>Either way the conflict leaves this list, and the replaced value stays in the history, so you can go back.</li>
            <li>Closed browsers on this computer get it now. Open browsers get it when they close, or when you restart them from here.</li>
          </ul>
        </ConfirmDialog>
      )}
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
          The command line does the same: <code>foxsync conflicts rules</code>.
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
