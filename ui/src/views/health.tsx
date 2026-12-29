import type { ComponentChildren } from "preact";
import { useEffect, useState } from "preact/hooks";
import { computerState, type ComputerState } from "../health";
import { clock } from "../format";
import { local, refresh, toast, useAsync, useOverview } from "../store";
import { runSyncJob } from "../syncrun";
import type { DeviceInfo, LocalHealth, LocalProblem, RepairPoint } from "../types";
import { Banner, IconCheck, Pill, ProgressLines, Spinner, useAction, ReportThis } from "../ui";

/** A computer's state as one pill. While the server cannot be reached, nothing old is shown as fine. */
export function ComputerPill({ d, now }: { d: Pick<DeviceInfo, "health" | "last_seen_at" | "too_old_to_sync">; now: number }) {
  const { error } = useOverview();
  const s = computerState(d, now);
  if (s.kind === "server") return null;
  if (s.kind === "ok" && error) return <Pill level="neutral">Not checked since the server cannot be reached</Pill>;
  return (
    <Pill level={s.level} title={s.problems.map((p) => p.text).join(" ") || undefined}>
      {stateText(s)}
    </Pill>
  );
}

export const stateText = (s: ComputerState) => (s.kind === "away" && s.seen !== null ? `${s.label} ${clock(s.seen)}` : s.label);

/** The reasons and what to do at that computer; nothing when there is none. */
export function ComputerProblems({ d, now }: { d: Pick<DeviceInfo, "health" | "last_seen_at" | "too_old_to_sync">; now: number }) {
  const s = computerState(d, now);
  if (!s.problems.length) return null;
  return (
    <ul class="small" data-testid="computer-problems">
      {s.problems.map((p) => (
        <li key={p.code}>
          {p.text} <span class="muted">{p.fix}</span>
        </li>
      ))}
      {!s.recent && s.seen !== null && <li class="muted">This was at its last contact, {clock(s.seen)}.</li>}
    </ul>
  );
}

/** The health check of this computer (local app), asked again every 15 s. */
export function useHealth(on: boolean) {
  const h = useAsync(async () => {
    const r = on ? await local().health() : null;
    return r && Array.isArray(r.problems) ? r : null; // anything else says nothing: no line, and no broken page
  }, [on]);
  useEffect(() => {
    if (!on) return;
    const t = setInterval(() => document.visibilityState === "visible" && h.reload(), 15_000);
    return () => clearInterval(t);
  }, []);
  return h;
}
export type HealthData = ReturnType<typeof useHealth>;

const RESULT = { fine: "Fine", fixed: "Fixed", failed: "Not fixed" } as const;

/** What Repair found, point by point. */
export function RepairPoints({ points }: { points: RepairPoint[] }) {
  return (
    <ul class="stack" data-testid="repair-points" style="list-style:none;padding:0;margin:12px 0 0">
      {points.map((p) => (
        <li key={p.name} data-testid="repair-point" data-result={p.result}>
          <span class={"pill " + (p.result === "failed" ? "bad" : p.result === "fixed" ? "warn" : "ok")}>{RESULT[p.result]}</span> <strong>{p.name}.</strong> <span class="wrapany">{p.text}</span>
        </li>
      ))}
    </ul>
  );
}

/** foxsync itself does this: the Repair button, with what it did and whether it worked. */
export function RepairButton({ reload, primary }: { reload: () => void; primary?: boolean }) {
  const a = useAction();
  const [points, setPoints] = useState<RepairPoint[]>();
  const run = async () => {
    setPoints(undefined);
    const after = await a.run((onProgress) => local().repair((j) => onProgress(j.progress)));
    setPoints(after?.points);
    reload();
    void refresh();
    if (!after) return;
    const failed = after.points?.filter((p) => p.result === "failed").map((p) => p.name) ?? [];
    const wrong = after.problems.some((p) => p.why !== "switched_off"); // what the person switched off is no fault
    if (failed.length) toast(`Repair is done. Not put right: ${failed.join(", ")}.`, true);
    else if (wrong) toast("Repair is done. Something still needs you.", true);
    else toast(after.level === "ok" ? "foxsync on this computer works." : "Repair is done.", false);
  };
  return (
    <>
      <button class={"btn" + (primary ? " primary" : "")} data-testid="repair" disabled={a.busy} onClick={run}>
        {a.busy && <Spinner label="Repairing" />} Repair
      </button>
      {a.busy && <ProgressLines lines={a.progress} />}
      {a.error && <Failed what="Repair did not work." error={a.error} />}
      {points && <RepairPoints points={points} />}
    </>
  );
}

const Failed = ({ what, error }: { what: string; error: Error }) => (
  <div class="small" role="alert" data-testid="health-failed">
    {what} Try again in a few minutes; if it stays, tell your administrator.
    <details>
      <summary>Details</summary>
      <span class="wrapany">{error.message}</span>
    </details>
    <ReportThis text={`${what} ${error.message}`} />
  </div>
);

function TryAgain({ kind, reload }: { kind: "retry_update" | "retry_sync"; reload: () => void }) {
  const a = useAction();
  const run = async () => {
    await a.run(async () => {
      if (kind === "retry_update") await local().installUpdate();
      else await runSyncJob("all", "sync-all", {}, () => {});
    });
    reload();
    void refresh();
  };
  return (
    <>
      <button class="btn" data-testid="health-retry" disabled={a.busy} onClick={run}>
        {a.busy && <Spinner />} Try again
      </button>
      {a.error && <Failed what="That did not work." error={a.error} />}
    </>
  );
}

/**
 * The health of this computer: one line when all is well, the reason first when not. `hide` are codes the page says
 * elsewhere.
 */
export function HealthLine({ health, hide = [], tail }: { health: HealthData; hide?: string[]; tail?: ComponentChildren }) {
  const h: LocalHealth | null = health.data;
  if (health.error)
    return (
      <div style="margin-bottom:12px" data-testid="health-gone">
        <Banner level="bad" title="foxsync on this computer does not answer.">
          Open foxsync again from the tray icon or the application menu.
        </Banner>
      </div>
    );
  if (!h) return null;
  if (h.level === "ok")
    return (
      <p class="okmark" role="status" data-testid="health-ok" style="display:flex;margin:0 0 12px">
        <IconCheck /> foxsync on this computer works.{tail}
      </p>
    );
  const list = h.problems.filter((p) => !hide.includes(p.code));
  if (!list.length) return null;
  const [first, ...rest] = list as [LocalProblem, ...LocalProblem[]];
  const actions = [...new Set(list.map((p) => p.action).filter(Boolean))];
  return (
    <div style="margin-bottom:12px" data-testid="health">
      <Banner level={list.some((p) => p.level === "broken") ? "bad" : "warn"} title={first.text}>
        {first.fix}
        {rest.length > 0 && (
          <ul>
            {rest.map((p, i) => (
              <li key={p.code + i}>
                {p.text} {p.fix}
              </li>
            ))}
          </ul>
        )}
        {actions.length > 0 && (
          <div class="row" style="margin-top:8px">
            {actions.includes("repair") && <RepairButton reload={health.reload} primary />}
            {actions.includes("retry_update") && <TryAgain kind="retry_update" reload={health.reload} />}
            {actions.includes("retry_sync") && <TryAgain kind="retry_sync" reload={health.reload} />}
          </div>
        )}
      </Banner>
    </div>
  );
}

/** Settings, This computer: the health line and a Repair button that is always there. */
export function HealthSettings() {
  const health = useHealth(true);
  const repairInLine = health.data?.problems.some((p) => p.action === "repair");
  // the card "Syncing in the background" on this page says that, with the button
  const off = health.data?.problems.some((p) => p.why === "switched_off");
  return (
    <section class="block" aria-label="Repair foxsync">
      <header>
        <h3>Check and repair</h3>
      </header>
      <div class="card pad">
        <HealthLine health={health} hide={off ? ["sync_stopped"] : []} />
        {(health.data || health.error) && !repairInLine && (
          <>
            <p class="small muted">Puts the program files, the start at sign-in and the background sync back.</p>
            <RepairButton reload={health.reload} />
          </>
        )}
      </div>
    </section>
  );
}
