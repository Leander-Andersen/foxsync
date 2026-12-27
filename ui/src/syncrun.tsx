import type { ComponentChildren } from "preact";
import { useState } from "preact/hooks";
import { ApiError } from "./backend";
import { clockSec, plural } from "./format";
import { local, refresh, setReport } from "./store";
import type { JobState, SyncReport, SyncVariantResult } from "./types";
import { Chip, IconCheck, Pill } from "./ui";

/** Run a sync job of the local GUI (one profile, or all) and keep its result on the page. */
export async function runSyncJob(scope: string, path: string, body: unknown, onProgress?: (j: JobState) => void): Promise<SyncReport> {
  let rep: SyncReport;
  try {
    const r = await local().job<{ variants: SyncVariantResult[]; skipped?: SyncReport["skipped"]; finished_at?: number }>(path, body, onProgress);
    const variants = r.variants ?? [];
    rep = { at: r.finished_at ?? Date.now(), ok: variants.every((v) => !v.error), scope, variants, skipped: r.skipped };
  } catch (e) {
    const res = (e as ApiError).result as { variants?: SyncVariantResult[]; skipped?: SyncReport["skipped"] } | undefined;
    rep = { at: Date.now(), ok: false, scope, variants: res?.variants ?? [], skipped: res?.skipped, error: (e as Error).message };
  }
  setReport(rep);
  await refresh(); // every list on screen now shows the new server times
  return rep;
}

type Level = "ok" | "warn" | "bad";
const KIND_LEVEL: Record<string, Level> = { uploaded: "ok", downloaded: "ok", both: "ok", nothing: "ok", deferred: "warn", conflict: "bad", error: "bad" };
const rank: Record<Level, number> = { ok: 0, warn: 1, bad: 2 };

const levelOf = (v: SyncVariantResult): Level => (v.error || v.conflict ? "bad" : (KIND_LEVEL[v.kind ?? ""] ?? "ok"));

/** One synced profile with the local browser copies that were synced for it. */
export interface SyncGroup {
  key: string;
  name: string;
  copies: SyncVariantResult[];
  level: Level;
  label: string;
}

/** Group the per-folder results by logical profile (the id when the result has it, else the name); order of first appearance. */
export function groupVariants(vs: SyncVariantResult[]): SyncGroup[] {
  const groups = new Map<string, SyncGroup>();
  for (const v of vs) {
    const key = v.logical_id || "name:" + (v.logical_name || v.name);
    let g = groups.get(key);
    if (!g) {
      g = { key, name: v.logical_name || v.name, copies: [], level: "ok", label: "" };
      groups.set(key, g);
    }
    g.copies.push(v);
  }
  for (const g of groups.values()) {
    g.level = g.copies.map(levelOf).reduce<Level>((a, b) => (rank[b] > rank[a] ? b : a), "ok");
    const kinds = g.copies.map((c) => c.kind);
    g.label =
      g.level === "bad"
        ? kinds.includes("conflict") ? "Conflict" : "Problem"
        : g.level === "warn"
          ? "Files deferred"
          : kinds.every((k) => k === "nothing") ? "Nothing changed" : "Updated";
  }
  return [...groups.values()];
}

/** The result of the last sync, with its time: a card per synced profile, a compact row per browser copy. Stays until the next sync. */
export function SyncReportView({ r, title = "Last sync" }: { r: SyncReport; title?: string }) {
  const groups = groupVariants(r.variants);
  const bad = groups.filter((g) => g.level === "bad").length;
  const level: Level = !r.ok || bad > 0 ? "bad" : r.variants.some((v) => v.kind === "deferred") ? "warn" : "ok";
  const nothing = r.variants.length > 0 && r.variants.every((v) => v.kind === "nothing") && r.ok;
  return (
    <div class={"syncreport " + level} role="status" data-testid="sync-report">
      <div class="sr-head">
        {level === "ok" && <span class="okmark"><IconCheck /></span>}
        <span class="t">
          {title} at {clockSec(r.at)}:{" "}
          {r.error && r.variants.length === 0
            ? "did not finish"
            : nothing
              ? "everything was already up to date"
              : bad > 0
                ? `${plural(bad, "profile")} with a problem`
                : "finished"}
        </span>
      </div>
      {r.error && <div class="sr-head small">{r.error}</div>}
      {groups.length > 0 && (
        <Folded closed={nothing}>
        <div class="syncgroups">
          {groups.map((g) => (
            <section class="syncgroup" key={g.key} aria-label={g.name}>
              <header>
                <h4>{g.name}</h4>
                {g.level === "ok" ? <span class="muted small">{g.label}</span> : <Pill level={g.level}>{g.label}</Pill>}
              </header>
              {g.copies.map((v) => (
                <CopyRow key={v.path} v={v} groupLevel={g.level} />
              ))}
            </section>
          ))}
        </div>
        </Folded>
      )}
      {r.skipped && r.skipped.length > 0 && (
        <div class="small muted sr-head">Skipped: {r.skipped.map((s) => `${s.name} (${s.why})`).join("; ")}</div>
      )}
    </div>
  );
}

/** With nothing changed one line says it all: the rest is behind Details. */
function Folded({ closed, children }: { closed: boolean; children: ComponentChildren }) {
  if (!closed) return <>{children}</>;
  return (
    <details class="more sr-head">
      <summary>Details</summary>
      {children}
    </details>
  );
}

function CopyRow({ v, groupLevel }: { v: SyncVariantResult; groupLevel: Level }) {
  const lvl = levelOf(v);
  return (
    <div class="copyrow">
      <div class="who">
        <Chip family={v.family} />
        <span class="folder" title={v.path}>{v.name}</span>
      </div>
      <div class="res">
        {lvl !== "ok" && lvl !== groupLevel && <Pill level={lvl}>{kindWord(v.error ? "error" : v.kind ?? "error")}</Pill>}
        {v.uploaded && (
          <div>
            <span class="lbl">Uploaded:</span> {v.uploaded}
          </div>
        )}
        {v.downloaded && (
          <div>
            <span class="lbl">Downloaded:</span> {v.downloaded}
          </div>
        )}
        {v.note && <div class="muted">{v.note}</div>}
        {v.deferred && v.deferred.length > 0 && <DeferredFiles files={v.deferred} />}
        {v.warnings && v.warnings.length > 0 && <div class="muted">{v.warnings.join("; ")}</div>}
        {v.error && <div>{v.error}</div>}
      </div>
    </div>
  );
}

const base = (p: string) => p.split(/[\\/]/).filter(Boolean).pop() ?? p;

/** Deferred files by short name (full path in the tooltip); more than three sit behind a visible toggle. */
function DeferredFiles({ files }: { files: string[] }) {
  const [all, setAll] = useState(false);
  const shown = all ? files : files.slice(0, 3);
  return (
    <div>
      <div class="muted">Deferred until the browser closes:</div>
      <ul class="files">
        {shown.map((f) => (
          <li key={f} title={f}>
            {base(f)}
          </li>
        ))}
      </ul>
      {files.length > 3 && (
        <button class="btn sm ghost toggle" aria-expanded={all} onClick={() => setAll(!all)}>
          {all ? "Show fewer" : `and ${files.length - 3} more`}
        </button>
      )}
    </div>
  );
}

function kindWord(k: string): string {
  return { uploaded: "Uploaded", downloaded: "Downloaded", both: "Uploaded and downloaded", nothing: "Nothing changed", deferred: "Files deferred", conflict: "Conflict", error: "Error" }[k] ?? k;
}
