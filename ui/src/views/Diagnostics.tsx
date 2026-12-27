// The pages of the diagnostics module (DESIGN section 101): the question (first setup and overview), the setting
// (Settings). The administrator's page is admin/Diagnostics.tsx.
import type { ComponentChildren } from "preact";
import { useState } from "preact/hooks";
import { diagChoose, diagStatus, type DiagStatus } from "../diagApi";
import { isLocal, toast, useAsync } from "../store";
import { ErrorBox, Loading, Pill, Spinner, useAction } from "../ui";

function WhatIsSent() {
  return (
    <>
      <p class="small" data-testid="diag-who">
        The administrator of your foxsync server sees it, with the name of the computer and of your account.
      </p>
      <details data-testid="diag-what">
        <summary>What is sent?</summary>
        <p class="small">Only when something fails or is slow, or when both sides changed the same thing (a conflict):</p>
        <ul class="small">
          <li>the time, and how often it happened</li>
          <li>the foxsync version; Windows or Linux, its version number and the processor type</li>
          <li>the browser family (Firefox, Waterfox, Chrome and so on)</li>
          <li>which step it was, and an error code from a fixed list</li>
          <li>for a conflict, what kind of thing it was (bookmark, setting, extension and so on) and how many</li>
          <li>how long it took, rounded numbers of files and bytes, and the memory foxsync used</li>
          <li>a random number that only keeps one report from being counted twice</li>
        </ul>
        <p class="small">Never error messages, profile or file names, folders, addresses, sites or keys. It is deleted after 14 days, and at once when you turn this off.</p>
      </details>
    </>
  );
}

/** The two answers, equal and with nothing preselected. */
function Answers({ choice, onDone, big, onLater }: { choice: DiagStatus["choice"]; onDone: (s: DiagStatus) => void; big?: boolean; onLater?: () => void }) {
  const a = useAction();
  const answer = (on: boolean) =>
    void a.run(async () => {
      const s = await diagChoose(on);
      toast(on ? "Diagnostics are on. Thank you." : "Diagnostics are off.");
      onDone(s);
    });
  const cls = big ? "btn big" : "btn";
  return (
    <>
      {a.error && <ErrorBox error={a.error} what="Could not save your answer" />}
      <div class="answers" role="group" aria-label="Diagnostics">
        <button class={cls} data-testid="diag-yes" aria-pressed={choice ? choice === "on" : undefined} disabled={a.busy} onClick={() => answer(true)}>
          Send diagnostics
        </button>
        <button class={cls} data-testid="diag-no" aria-pressed={choice ? choice === "off" : undefined} disabled={a.busy} onClick={() => answer(false)}>
          Don't send
        </button>
      </div>
      {a.busy && <Spinner label="Saving" />}
      {/* nothing is sent without an answer, and the overview asks again: a failing save never holds up the setup */}
      {a.error && onLater && (
        <div class="row">
          <button class={cls} data-testid="diag-later" disabled={a.busy} onClick={onLater}>
            Go on, ask me later
          </button>
        </div>
      )}
    </>
  );
}

const asks = (s: DiagStatus) => s.available && s.server_on && !s.choice;

function Question({ onDone, heading, onLater }: { onDone: (s: DiagStatus) => void; heading?: boolean; onLater?: () => void }) {
  const H = heading ? "h2" : "h3";
  return (
    <>
      <H>Help fix problems?</H>
      <p>When syncing or an update fails, foxsync can tell the administrator of your server which step failed and how often, and what kind of thing conflicted. One answer counts for your whole account, and you can change it in Settings.</p>
      <WhatIsSent />
      <Answers choice="" onDone={onDone} big={heading} onLater={onLater} />
    </>
  );
}

/** A step of the first setup: shown in place of what follows until it is answered (or nothing is to be asked). */
export function DiagGate({ on, children }: { on: boolean; children: ComponentChildren }) {
  const s = useAsync(async () => (on ? diagStatus() : null), [on]);
  const [answered, setAnswered] = useState(false);
  if (!on || answered || s.error) return <>{children}</>;
  if (!s.data) return <Loading what="One moment…" />;
  if (!asks(s.data)) return <>{children}</>;
  return (
    <div class="stack" data-testid="diag-setup">
      <Question heading onDone={() => setAnswered(true)} onLater={() => setAnswered(true)} />
    </div>
  );
}

/** Accounts that were never asked: once, on the overview. */
export function DiagQuestion() {
  const s = useAsync(diagStatus, []);
  const [answered, setAnswered] = useState(false);
  if (answered || !s.data || !asks(s.data)) return null;
  return (
    <section class="card pad stack" aria-label="Diagnostics" data-testid="diag-question" style="margin-bottom:12px">
      <Question onDone={() => setAnswered(true)} />
    </section>
  );
}

/** Settings, on the website and in the local app. */
export function DiagSetting() {
  const s = useAsync(diagStatus, []);
  const [saved, setSaved] = useState<DiagStatus | null>(null);
  const d = saved ? { ...saved, sent: saved.sent.length ? saved.sent : (s.data?.sent ?? []) } : s.data;
  if (s.error)
    return (
      <section class="block" aria-label="Diagnostics">
        <header>
          <h3>Diagnostics</h3>
        </header>
        <ErrorBox error={s.error} retry={s.reload} what="Could not read the diagnostics setting" />
      </section>
    );
  if (!d?.available) return null;
  return (
    <section class="block" aria-label="Diagnostics" data-testid="diag-setting">
      <header>
        <h3>Diagnostics</h3>
      </header>
      <div class="card pad stack">
        {!d.server_on ? (
          <p data-testid="diag-server-off">The administrator switched diagnostics off for the whole server. Nothing is sent.</p>
        ) : (
          <>
            <p>
              <Pill level={d.choice === "on" ? "ok" : "neutral"}>{d.choice === "on" ? "On" : d.choice === "off" ? "Off" : "Not answered"}</Pill>{" "}
              For your whole account: tell the administrator which step failed and how often.
              {d.choice === "on" ? " Choosing Don't send also deletes what was sent." : " Nothing is sent now."}
            </p>
            <Answers
              choice={d.choice}
              onDone={(n) => {
                setSaved(n);
              }}
            />
          </>
        )}
        <WhatIsSent />
        {isLocal() && (
          <details data-testid="diag-sent">
            <summary>Sent from this computer ({d.sent.length})</summary>
            {d.sent.length === 0 ? (
              <p class="small muted">Nothing has been sent from this computer.</p>
            ) : (
              <>
                <p class="small muted">The last events, newest first, exactly as they were sent.</p>
                <pre class="small" tabIndex={0} style="white-space:pre-wrap;overflow-wrap:anywhere;max-height:320px;overflow:auto">
                  {[...d.sent].reverse().map((e) => JSON.stringify(e) + "\n")}
                </pre>
              </>
            )}
          </details>
        )}
      </div>
    </section>
  );
}
