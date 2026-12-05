import { useState } from "preact/hooks";
import { liveDevices, variantRows } from "../derive";
import { diffLines, hunks, splitLines } from "../diff";
import { absTime, bytes, familyName, plural } from "../format";
import { backend, isLocal, local, refresh, toast, useAsync, useOverview } from "../store";
import type { Conflict, ConflictGroup, JobState, ValueView } from "../types";
import { Banner, Chip, ConfirmDialog, Empty, ErrorBox, IconChevron, Loading, PageHead, Pill, ProgressLines, Spinner, Time, useAction } from "../ui";

export function Conflicts() {
  return (
    <>
      <PageHead
        title="Conflicts"
        sub="When two devices changed the same thing at the same time, foxsync keeps one version and saves the other here. Nothing is lost until you decide."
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
};

function ValueBox({ title, v, kind, kept }: { title: string; v: ValueView; kind: string; kept?: boolean }) {
  return (
    <div class={"side-box" + (kept ? " kept" : "")}>
      <h4>{title}</h4>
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

function LocalConflicts() {
  const g = useAsync(() => local().conflicts(), []);
  const { data: ov } = useOverview();
  if (g.loading && !g.data) return <Loading what="Decrypting conflicts…" />;
  if (g.error) return <ErrorBox error={g.error} retry={g.reload} what="Could not load conflicts" />;
  const groups = g.data!;
  if (groups.length === 0)
    return (
      <Empty title="No conflicts">
        <p>All profiles merged cleanly. If two devices ever change the same preference or bookmark at once, it shows up here{ov ? "" : ""}.</p>
      </Empty>
    );
  return (
    <div class="stack">
      {groups.map((grp) => (
        <Group key={grp.profile_id} g={grp} onDone={() => (g.reload(), refresh())} />
      ))}
    </div>
  );
}

function Group({ g, onDone }: { g: ConflictGroup; onDone: () => void }) {
  const [sel, setSel] = useState<Set<string>>(new Set());
  const [confirm, setConfirm] = useState<null | { ids: string[]; action: "keep_other" | "keep_current" }>(null);
  const a = useAction();
  const byId = new Map(g.conflicts.map((c) => [c.id, c]));
  const kinds = [...new Set(g.conflicts.map((c) => c.kind))];
  const toggle = (id: string) => setSel((s) => (s.has(id) ? new Set([...s].filter((x) => x !== id)) : new Set(s).add(id)));
  const swappable = [...sel].filter((id) => byId.get(id)?.can_swap);

  const resolve = async (ids: string[], action: "keep_other" | "keep_current") => {
    // one request per (layer, snapshot): each layer has its own history
    const by = new Map<string, Conflict[]>();
    for (const id of ids) {
      const c = byId.get(id)!;
      const k = c.layer + "|" + c.snapshot;
      by.set(k, [...(by.get(k) ?? []), c]);
    }
    const out = await a.run(async (onP) => {
      const msgs: string[] = [];
      for (const list of by.values()) {
        const first = list[0]!;
        const r = await local().job("profiles/" + g.profile_id + "/conflicts/resolve", { layer: first.layer, snapshot: first.snapshot, ids: list.map((c) => c.id), action }, (j: JobState) => onP([...msgs, ...j.progress]));
        msgs.push(`${familyName(first.layer)}: ${plural(r.resolved, "conflict")} resolved`);
        if (r.queued?.length) msgs.push(`Open browsers (${r.queued.join(", ")}) apply it when they close`);
        if (r.applied_to?.length) msgs.push(`Applied to ${r.applied_to.join(", ")}`);
      }
      return msgs;
    });
    if (out) {
      toast(out.join(". "));
      setSel(new Set());
      onDone();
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
        <Pill level="bad">{plural(g.conflicts.length, "conflict")}</Pill>
        <span class="right row">
          <button class="btn sm" onClick={() => setSel(new Set(g.conflicts.map((c) => c.id)))}>
            Select all
          </button>
          <button class="btn sm" disabled={swappable.length === 0 || a.busy} onClick={() => setConfirm({ ids: swappable, action: "keep_other" })}>
            Keep other side ({swappable.length})
          </button>
          <button class="btn sm" disabled={sel.size === 0 || a.busy} onClick={() => setConfirm({ ids: [...sel], action: "keep_current" })}>
            Dismiss ({sel.size})
          </button>
        </span>
      </header>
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
                <input type="checkbox" checked={sel.has(c.id)} onChange={() => toggle(c.id)} aria-label={`Select ${c.key}`} />
                <div>
                  <div class="row">
                    <strong class="mono">{c.kind === "bookmark" ? c.current.title || c.other.title || c.key : c.key}</strong>
                    <Chip family={c.layer} />
                    <span class="muted small">
                      merged <Time ms={c.at * 1000} />
                    </span>
                  </div>
                  <div class="sides">
                    <ValueBox title="Kept (in use now)" v={c.current} kind={c.kind} kept />
                    <ValueBox title="Other side (saved)" v={c.other} kind={c.kind} />
                  </div>
                  {c.kind === "file" && c.current.body !== undefined && c.other.body !== undefined && <DiffView kept={c.current.body} other={c.other.body} />}
                  {c.note && <p class="muted small">{c.note}</p>}
                  <div class="row">
                    <button class="btn sm" disabled={!c.can_swap || a.busy} onClick={() => setConfirm({ ids: [c.id], action: "keep_other" })}>
                      Keep other side
                    </button>
                    <button class="btn sm ghost" disabled={a.busy} onClick={() => setConfirm({ ids: [c.id], action: "keep_current" })}>
                      Dismiss
                    </button>
                  </div>
                </div>
              </article>
            ))}
        </div>
      ))}
      {confirm && (
        <ConfirmDialog
          title={confirm.action === "keep_other" ? `Keep the other side of ${plural(confirm.ids.length, "conflict")}?` : `Dismiss ${plural(confirm.ids.length, "conflict")}?`}
          confirmLabel={confirm.action === "keep_other" ? "Keep other side" : "Dismiss"}
          onClose={() => setConfirm(null)}
          onConfirm={() => resolve(confirm.ids, confirm.action).then(() => undefined)}
        >
          {confirm.action === "keep_other" ? (
            <ul class="small">
              <li>The saved value replaces the one in use, and this becomes a new version for every device.</li>
              <li>Closed browsers on this computer get it now. Open browsers get it when they close.</li>
              <li>The value being replaced stays in the history, so you can go back.</li>
            </ul>
          ) : (
            <p>The version in use stays. The saved other side is dropped from this list (it remains in the older versions of the history).</p>
          )}
        </ConfirmDialog>
      )}
    </section>
  );
}
