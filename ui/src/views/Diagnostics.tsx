// The pages of the diagnostics module (DESIGN section 101): the question (first setup and overview), the setting
// (Settings). The administrator's page is admin/Diagnostics.tsx.
import type { ComponentChildren } from "preact";
import { useState } from "preact/hooks";
import { diagChoose, diagDecline, diagLevel, diagStatus, type DiagLevel, type DiagStatus } from "../diagApi";
import { DETAILED_ADDS, untilWords } from "../diagWords";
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
          <li>for a conflict, what kind of thing it was (bookmark, setting, add-on and so on) and how many</li>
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
          Yes, report problems
        </button>
        <button class={cls} data-testid="diag-no" aria-pressed={choice ? choice === "off" : undefined} disabled={a.busy} onClick={() => answer(false)}>
          No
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
/** An administrator's question for the detailed level that waits for this person. */
const requested = (s: DiagStatus) => s.available && s.server_on && s.levels && !!s.detail_request && s.level !== "detailed";

/** The administrator asks; only the person switches it on. */
function Request({ onDone }: { onDone: (s: DiagStatus) => void }) {
  const a = useAction();
  const answer = (yes: boolean) =>
    void a.run(async () => {
      const s = await (yes ? diagLevel("detailed") : diagDecline());
      toast(yes ? "Detailed diagnostics are on. Thank you." : "The answer to your administrator is No.");
      onDone(s);
    });
  return (
    <div class="stack" data-testid="diag-request">
      <h3>Your administrator asks for detailed diagnostics</h3>
      <p>{DETAILED_ADDS}</p>
      {a.error && <ErrorBox error={a.error} what="Could not save your answer" />}
      <div class="answers" role="group" aria-label="Detailed diagnostics">
        <button class="btn" data-testid="diag-request-yes" disabled={a.busy} onClick={() => answer(true)}>
          Yes, for 7 days
        </button>
        <button class="btn" data-testid="diag-request-no" disabled={a.busy} onClick={() => answer(false)}>
          No
        </button>
      </div>
      {a.busy && <Spinner label="Saving" />}
    </div>
  );
}

const LEVELS: [DiagLevel, string, string][] = [
  ["off", "Off", "Nothing is sent. Choosing it also deletes what was sent."],
  ["errors", "Errors", "Which step failed and how often."],
  ["detailed", "Detailed", DETAILED_ADDS],
];

/** The slider: three radios in a row, chosen with the arrows or a tap and saved with a button. */
function LevelControl({ status, onDone }: { status: DiagStatus; onDone: (s: DiagStatus) => void }) {
  const [picked, setPicked] = useState<DiagLevel | "">("");
  const a = useAction();
  const value = picked || status.level;
  const levels = status.levels ? LEVELS : LEVELS.slice(0, 2);
  const save = (level: DiagLevel) =>
    void a.run(async () => {
      const s = await diagLevel(level);
      toast(level === "off" ? "Diagnostics are off." : level === "errors" ? "Diagnostics: errors only." : "Detailed diagnostics are on for 7 days.");
      setPicked("");
      onDone(s);
    });
  return (
    <div class="stack">
      <fieldset class="levels" data-testid="diag-levels" disabled={a.busy}>
        <legend>How much to report</legend>
        <div class={"levels-track n" + levels.length}>
          {levels.map(([level, label]) => (
            <label key={level} class={value === level ? "on" : ""}>
              <input type="radio" name="diag-level" value={level} data-testid={"diag-level-" + level} checked={value === level} onChange={() => setPicked(level)} />
              <span>{label}</span>
            </label>
          ))}
        </div>
      </fieldset>
      <p class="small" data-testid="diag-level-text" aria-live="polite">
        {LEVELS.find(([l]) => l === value)?.[2] ?? "Not answered. Nothing is sent."}
      </p>
      {status.level === "detailed" && value === "detailed" && (
        <p class="row">
          <span data-testid="diag-until">Detailed until {untilWords(status.detail_until)}. Then errors only again.</span>{" "}
          <button class="btn sm" data-testid="diag-renew" disabled={a.busy} onClick={() => save("detailed")}>
            Another 7 days
          </button>
        </p>
      )}
      {a.error && <ErrorBox error={a.error} what="Could not save your answer" />}
      {picked && picked !== status.level && (
        <div class="row">
          <button class="btn primary" data-testid="diag-save" disabled={a.busy} onClick={() => save(picked)}>
            {picked === "detailed" ? "Turn on Detailed for 7 days" : "Save"}
          </button>
          <button class="btn" disabled={a.busy} onClick={() => setPicked("")}>
            Cancel
          </button>
        </div>
      )}
      {a.busy && <Spinner label="Saving" />}
    </div>
  );
}

function Question({ onDone, heading, onLater }: { onDone: (s: DiagStatus) => void; heading?: boolean; onLater?: () => void }) {
  const H = heading ? "h2" : "h3";
  return (
    <>
      <H>May foxsync report problems?</H>
      <p>If something fails, your administrator sees which step failed, on which computer. Never your sites, bookmarks or file names. One answer counts for your whole account, and you can change it in Settings.</p>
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

/** On the overview: the question for accounts that were never asked, and an administrator's request. */
export function DiagQuestion() {
  const s = useAsync(diagStatus, []);
  const [answered, setAnswered] = useState(false);
  if (answered || !s.data || (!asks(s.data) && !requested(s.data))) return null;
  return (
    <section class="card pad stack diag-question" aria-label="Diagnostics" data-testid="diag-question">
      {requested(s.data) ? <Request onDone={() => setAnswered(true)} /> : <Question onDone={() => setAnswered(true)} />}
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
            <p data-testid="diag-now">
              <Pill level={d.level === "errors" || d.level === "detailed" ? "ok" : "neutral"}>
                {d.level === "detailed" ? "Detailed until " + untilWords(d.detail_until) : d.level === "errors" ? "Errors" : d.level === "off" ? "Off" : "Not answered"}
              </Pill>
            </p>
            <p>For your whole account: what the administrator learns when foxsync syncs.</p>
            {requested(d) && <Request onDone={setSaved} />}
            <LevelControl status={d} onDone={setSaved} />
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
