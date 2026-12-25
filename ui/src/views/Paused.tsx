import type { ComponentChildren } from "preact";
import { isLocal, local, refresh, remote, toast } from "../store";
import type { Overview } from "../types";
import { Banner, Spinner, useAction } from "../ui";

// "Syncing is paused" on the overview, for this computer and for the whole account, each with the way out. This
// computer is resumed in its own app only; the account is resumed there and on the website.

export const accountPaused = (ov: Overview) => !!(ov.account?.sync_settings?.paused ?? ov.account_paused);
export const isPaused = (ov: Overview) => !!ov.paused || accountPaused(ov);

export function PausedBanners({ ov }: { ov: Overview }) {
  return (
    <>
      {ov.paused && (
        <Paused title="Syncing is paused on this computer" testid="paused-computer" button="Resume on this computer" resume={() => local().resume()}>
          Nothing is uploaded or downloaded here until you resume (command: <code>foxsync resume</code>).
        </Paused>
      )}
      {accountPaused(ov) && (
        <Paused title="Syncing is paused for the whole account" testid="paused-account" button="Resume for all computers" resume={() => (isLocal() ? local() : remote()).setSettings({ paused: false })}>
          No computer of this account uploads or downloads. It was paused under <a href="#/settings">Settings</a>.
        </Paused>
      )}
    </>
  );
}

function Paused({ title, testid, button, resume, children }: { title: string; testid: string; button: string; resume: () => Promise<unknown>; children: ComponentChildren }) {
  const a = useAction();
  const go = async () => {
    const ok = await a.run(async () => {
      await resume();
      return true;
    });
    if (ok) {
      toast("Syncing is on again.");
      await refresh();
    }
  };
  return (
    <div style="margin-bottom:12px" data-testid={testid}>
      <Banner level="warn" title={title}>
        {children}
        <div style="margin-top:8px">
          <button class="btn primary" disabled={a.busy} onClick={go}>
            {a.busy && <Spinner />} {button}
          </button>
        </div>
        {a.error && <p>{a.error.message}</p>}
      </Banner>
    </div>
  );
}
