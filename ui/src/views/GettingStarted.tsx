import { ENROLL_CODE_MINUTES } from "../format";
import type { ComponentChildren } from "preact";
import { backend, isLocal } from "../store";
import { InstallCommands } from "../ui";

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
      <p class="muted">{what === "profiles" ? "A profile shows up here as soon as a computer links one. Three steps:" : "Add the first computer to start syncing. Three steps:"}</p>
      <ol class="gs-steps">
        {local ? (
          <>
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
            <Step n={2} title='Choose "Link" and give it a name'>
              The first upload starts right away and runs in the background after that.
            </Step>
            <Step
              n={3}
              title="Add your other computers"
              action={
                <a class="btn" href="#/devices">
                  Go to Devices
                </a>
              }
            >
              Install foxsync there, then approve the code it shows.
            </Step>
          </>
        ) : (
          <>
            <Step n={1} title="Install foxsync on a computer">
              Run this on that computer. It opens a setup page that shows a code.
              <InstallCommands origin={origin} />
            </Step>
            <Step
              n={2}
              title="Approve that computer here"
              action={
                backend.canAdmin ? (
                  <a class="btn primary" href="#/enroll">
                    Approve a device by code
                  </a>
                ) : undefined
              }
            >
              Type the code from its setup page. Codes are valid for {ENROLL_CODE_MINUTES} minutes.
            </Step>
            <Step
              n={3}
              title="Link a browser profile"
              action={
                <a class="btn" href="#/devices">
                  Go to Devices
                </a>
              }
            >
              On that computer, open foxsync, pick a profile and choose "Link".
            </Step>
          </>
        )}
      </ol>
    </section>
  );
}
