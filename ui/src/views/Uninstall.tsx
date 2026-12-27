import { render } from "preact";
import { useState } from "preact/hooks";
import { maybeOnlyKey } from "../derive";
import { local, useAsync } from "../store";
import type { UninstallResult } from "../backend";
import { Banner, ErrorBox, HoldButton, Spinner, useAction } from "../ui";
import { ShowRecoveryKey } from "./RecoveryKey";

/** Set once foxsync is removed: the page then no longer looks for its server (main.tsx). */
export const farewell = { said: false };

/** What replaces the whole page afterwards; its server ends right after this is shown. */
function Removed({ result, forgot }: { result: UninstallResult; forgot: boolean }) {
  return (
    <div class="main" data-testid="uninstalled">
      <h1>foxsync was removed from this computer</h1>
      <p style="margin-top:12px">
        Your browser profiles are as they were. {forgot ? "This computer's settings and encryption key are deleted." : "The settings and the encryption key are still here, so a new install goes on where this one stopped."} You can close this tab.
      </p>
      {result.notes.length > 0 && (
        <Banner level="warn" title="Please look at this">
          <ul>
            {result.notes.map((n) => (
              <li key={n}>{n}</li>
            ))}
          </ul>
        </Banner>
      )}
      <details style="margin-top:var(--s5)">
        <summary>What was removed</summary>
        <ul class="small mono">
          {result.done.map((d) => (
            <li key={d}>{d}</li>
          ))}
        </ul>
      </details>
    </div>
  );
}

/** Uninstall for this computer: same as `foxsync uninstall`, with --forget as a checkbox. */
export function Uninstall() {
  const a = useAction();
  const [forget, setForget] = useState(false);
  const st = useAsync(() => local().status(), []);
  const ov = useAsync(() => (forget ? local().overview() : Promise.resolve(null)), [forget]);
  const me = st.data?.device_id;
  const mine = ov.data?.devices.find((d) => d.id === me);
  const only = ov.data && mine ? maybeOnlyKey(ov.data, mine) : null;
  const go = async () => {
    const r = await a.run(() => local().uninstall(forget));
    if (!r) return;
    farewell.said = true;
    render(<Removed result={r} forgot={forget} />, document.getElementById("app")!);
    void local().shutdown().catch(() => {});
  };
  return (
    <div class="card pad" data-testid="uninstall">
      <p>Removes the program, the background sync and the tray icon from this computer. Your browser profiles stay exactly as they are, and what is synced stays on the server.</p>
      <label style="display:flex;gap:8px;align-items:flex-start;margin-top:12px">
        <input type="checkbox" checked={forget} disabled={a.busy} onChange={(e) => setForget((e.target as HTMLInputElement).checked)} />
        <span>Also remove this computer from my account and delete its foxsync settings, encryption key, backups and trash</span>
      </label>
      {!forget && (
        <p class="small muted" data-testid="keeps-listed">
          If you leave this off, the computer stays in your list of computers, and a new install goes on where this one stopped.
        </p>
      )}
      {forget && !ov.loading && only === true && (
        <Banner level="bad" title="Save your recovery key first">
          No other computer is known to have your encryption key. Without the recovery key nobody can read your synced data again. Show it below and save it first.
        </Banner>
      )}
      {forget && !ov.loading && only === null && st.data?.enrolled && (
        <Banner level="warn" title="Do you have your recovery key?">
          foxsync could not check whether another computer has your encryption key. If none has it, you need the recovery key to read your synced data again.
        </Banner>
      )}
      {forget && !!st.data?.key_ids?.length && <ShowRecoveryKey />}
      {a.error && <ErrorBox error={a.error} what="foxsync was not removed" />}
      <p style="margin-top:12px">
        {a.busy ? (
          <span>
            <Spinner /> Removing foxsync…
          </span>
        ) : (
          <HoldButton label="Uninstall foxsync" busyLabel="Removing…" title="Hold for 3 seconds to uninstall foxsync" onDone={() => void go()} />
        )}
      </p>
    </div>
  );
}
