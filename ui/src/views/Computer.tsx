import { useState } from "preact/hooks";
import { local, useAsync } from "../store";
import { Banner, ErrorBox, Loading, PageHead, ProgressLines, Spinner, useAction } from "../ui";
import type { RepairPoint } from "../types";
import { RepairPoints } from "./health";
import { Uninstall } from "./Uninstall";

/**
 * Repair and Remove for foxsync on this computer (DESIGN section 114). With the Linux package it is the computer-wide
 * program that serves this page, so it works when the person's own foxsync does not.
 */
export function Computer() {
  const info = useAsync(() => local().computer(), []);
  const a = useAction();
  const [points, setPoints] = useState<RepairPoint[]>();
  const run = async () => {
    setPoints(undefined);
    const r = await a.run((onProgress) => local().repair((j) => onProgress(j.progress)));
    if (r) setPoints(r.points ?? []);
    info.reload();
  };
  if (info.error) return <div class="main"><ErrorBox error={info.error} what="foxsync could not read this" /></div>;
  const v = info.data;
  if (!v) return <Loading what="Looking at this computer…" />;
  const failed = points?.some((p) => p.result === "failed");
  return (
    <div class="main" data-testid="computer">
      <PageHead title="Repair or remove foxsync" />
      <section class="block" aria-label="Repair">
        <header>
          <h3>Repair</h3>
        </header>
        <div class="card pad">
          <p>Checks the program, the command, the menu entry, the background sync and whether your settings can be read, and puts right what it can. Your synced data, your key and your browser profiles are not touched.</p>
          <p style="margin-top:12px">
            <button class="btn primary big" data-testid="computer-repair" disabled={a.busy} onClick={run}>
              {a.busy && <Spinner />} Repair
            </button>
          </p>
          {a.busy && <ProgressLines lines={a.progress} />}
          {a.error && <ErrorBox error={a.error} what="Repair did not work" />}
          {points && (
            <div style="margin-top:12px" data-testid="computer-done">
              <Banner level={failed ? "warn" : "ok"} title={failed ? "Repair is done. Not everything could be put right." : "Repair is done. foxsync is in order."}>
                {failed ? "The points marked “Not fixed” say what is left." : "You can close this tab and open foxsync from the application menu."}
              </Banner>
              <RepairPoints points={points} />
            </div>
          )}
        </div>
      </section>
      {v.installed && (
        <section class="block" aria-label="Remove">
          <header>
            <h3>Remove</h3>
          </header>
          <Uninstall />
        </section>
      )}
    </div>
  );
}
