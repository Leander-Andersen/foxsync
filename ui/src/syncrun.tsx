import { ApiError } from "./backend";
import { clockSec, plural } from "./format";
import { local, refresh, setReport } from "./store";
import type { JobState, SyncReport, SyncVariantResult } from "./types";
import { IconCheck, Pill } from "./ui";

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

const KIND_LEVEL: Record<string, "ok" | "warn" | "bad" | "info"> = { uploaded: "ok", downloaded: "ok", both: "ok", nothing: "ok", deferred: "warn", conflict: "bad", error: "bad" };

/** The result of the last sync, with its time, per profile and in both directions. Stays until the next sync. */
export function SyncReportView({ r, title = "Last sync" }: { r: SyncReport; title?: string }) {
  const bad = r.variants.filter((v) => v.error || v.conflict).length;
  const level = !r.ok || bad > 0 ? "bad" : r.variants.some((v) => v.kind === "deferred") ? "warn" : "ok";
  const nothing = r.variants.length > 0 && r.variants.every((v) => v.kind === "nothing") && r.ok;
  return (
    <div class={"banner " + level} role="status" data-testid="sync-report">
      {level === "ok" ? <IconCheck /> : null}
      <div style="width:100%">
        <div class="t">
          {title} at {clockSec(r.at)}:{" "}
          {r.error && r.variants.length === 0
            ? "did not finish"
            : nothing
              ? "everything was already up to date"
              : bad > 0
                ? `${plural(bad, "profile")} with a problem`
                : "finished"}
        </div>
        {r.error && <div class="d">{r.error}</div>}
        {r.variants.length > 0 && (
          <div class="syncrows">
            {r.variants.map((v) => (
              <div class="syncrow" key={v.path}>
                <div>
                  <strong>{v.logical_name || v.name}</strong> <span class="muted small">{v.name !== v.logical_name ? v.name : ""}</span>{" "}
                  {v.kind && <Pill level={KIND_LEVEL[v.kind] ?? "neutral"}>{kindWord(v.kind)}</Pill>}
                </div>
                {v.uploaded && (
                  <div class="small">
                    <span class="muted">Uploaded:</span> {v.uploaded}
                  </div>
                )}
                {v.downloaded && (
                  <div class="small">
                    <span class="muted">Downloaded:</span> {v.downloaded}
                  </div>
                )}
                {v.note && <div class="small muted">{v.note}</div>}
                {v.deferred && v.deferred.length > 0 && (
                  <div class="small muted">Deferred until the browser closes: {v.deferred.join(", ")}</div>
                )}
                {v.warnings && v.warnings.length > 0 && <div class="small muted">{v.warnings.join("; ")}</div>}
                {v.error && <div class="small">{v.error}</div>}
              </div>
            ))}
          </div>
        )}
        {r.skipped && r.skipped.length > 0 && (
          <div class="small muted" style="margin-top:6px">
            Skipped: {r.skipped.map((s) => `${s.name} (${s.why})`).join("; ")}
          </div>
        )}
      </div>
    </div>
  );
}

function kindWord(k: string): string {
  return { uploaded: "Uploaded", downloaded: "Downloaded", both: "Uploaded and downloaded", nothing: "Nothing changed", deferred: "Files deferred", conflict: "Conflict", error: "Error" }[k] ?? k;
}

