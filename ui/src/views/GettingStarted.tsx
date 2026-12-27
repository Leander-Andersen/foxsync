import { ENROLL_CODE_MINUTES } from "../format";
import type { ComponentChildren } from "preact";
import { backend, isLocal } from "../store";
import { InstallCommands } from "./Install";

function Step({ n, title, children, action }: { n: number; title: string; children?: ComponentChildren; action?: ComponentChildren }) {
  return (
    <li class="gs-step">
      <span class="gs-n" aria-hidden="true">
        {n}
      </span>
      <div class="gs-body">
        <div class="gs-title">{title}</div>
        {children && <div class="muted small">{children}</div>}
        {action && <div class="gs-action">{action}</div>}
      </div>
    </li>
  );
}

/** Shown instead of empty tables when the account has no profiles or computers yet: what to do next, one button per step. */
export function GettingStarted({ what }: { what: "profiles" | "devices" }) {
  const local = isLocal();
  const origin = location.origin;
  return (
    <section class="card pad gs" aria-label="Getting started" data-testid="getting-started">
      <h2 class="gs-h">{what === "profiles" ? "Nothing to sync yet" : "No computers yet"}</h2>
      {local ? (
        <>
          <p class="muted">A profile shows up here as soon as a computer syncs one. Three steps:</p>
          <ol class="gs-steps">
            <Step
              n={1}
              title="Pick a browser profile on this computer"
              action={
                <a class="btn primary" href="#/local">
                  Open This computer
                </a>
              }
            >
              foxsync lists the Firefox and Waterfox profiles it found here.
            </Step>
            <Step n={2} title='Choose "Sync" and give it a name'>
              The first upload starts right away and runs in the background after that.
            </Step>
            <Step
              n={3}
              title="Add your other computers"
              action={
                <a class="btn" href="#/devices">
                  Go to Computers
                </a>
              }
            >
              Install foxsync there, then connect it on the website.
            </Step>
          </ol>
        </>
      ) : (
        <>
          <p class="muted">Two steps and it syncs.</p>
          {/Android|iPhone|iPad|Mobi/i.test(navigator.userAgent) && (
            <p data-testid="on-phone">
              <strong>Do this on the computer you want to sync.</strong>
            </p>
          )}
          <ol class="gs-steps">
            <Step n={1} title="Install foxsync on your computer">
              <InstallCommands origin={origin} />
            </Step>
            <Step
              n={2}
              title="Connect it"
              action={
                backend.canAdmin ? (
                  <a class="btn primary" href="#/enroll">
                    Type the code
                  </a>
                ) : undefined
              }
            >
              foxsync opens and shows a code. Press <strong>Open the approval page</strong> there, or type the code here. A code is valid for {ENROLL_CODE_MINUTES} minutes.
            </Step>
          </ol>
        </>
      )}
    </section>
  );
}
