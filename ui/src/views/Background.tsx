// "foxsync is not syncing in the background" on the overview of the local app, with the way to start it. The tray
// says the same.
import { useEffect } from "preact/hooks";
import { local, refresh, toast, useAsync } from "../store";
import type { LocalStatus } from "../types";
import { Banner, Spinner, useAction } from "../ui";

/** How long nothing must have been heard of the background sync before the page says so (a restart takes seconds). */
export const QUIET_MS = 5 * 60_000;

export const notSyncing = (s: LocalStatus | null | undefined, now = Date.now()) =>
  !!s && !s.stage && s.daemon_running === false && (!!s.service_optout || now - (s.daemon_seen_at ?? 0) > QUIET_MS);

/** The status of the background sync, asked again every 15 s. */
export function useBackground(on: boolean) {
  const s = useAsync(async () => (on ? local().status() : null), [on]);
  useEffect(() => {
    if (!on) return;
    const t = setInterval(() => document.visibilityState === "visible" && s.reload(), 15_000);
    return () => clearInterval(t);
  }, []);
  return s;
}

export function BackgroundBanner({ status, reload }: { status: LocalStatus; reload: () => void }) {
  const a = useAction();
  const start = async () => {
    const ok = await a.run(async () => {
      await local().enableBackgroundSync();
      // it was asked to start; only a look shows whether it did
      for (let i = 0; i < 10; i++) {
        if ((await local().status()).daemon_running) return true;
        await new Promise((r) => setTimeout(r, 500));
      }
      throw new Error("It was started, but it is not running.");
    });
    if (ok) {
      toast("foxsync is syncing in the background again.");
      reload();
      void refresh();
    }
  };
  return (
    <div style="margin-bottom:12px" data-testid="not-running">
      <Banner level={status.service_optout && !a.error ? "warn" : "bad"} title={a.error ? "foxsync could not start syncing in the background." : status.service_optout ? "Syncing in the background is turned off." : "foxsync is not syncing in the background."}>
        {a.error ? "Restart this computer and look here again. If it stays, tell your administrator." : "Nothing is synced by itself until it runs again."}
        {a.error && (
          <details>
            <summary>Details</summary>
            {a.error.message}
          </details>
        )}
        <div style="margin-top:8px">
          <button class="btn primary" data-testid="start-background" disabled={a.busy} onClick={start}>
            {a.busy && <Spinner label="Starting" />} {a.error ? "Try again" : "Start it"}
          </button>
        </div>
      </Banner>
    </div>
  );
}
