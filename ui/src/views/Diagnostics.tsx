// The pages of the diagnostics module (DESIGN section 101): the question (first setup and overview), the setting
// (Settings), and the administrator's page.
import type { ComponentChildren } from "preact";
import { useState } from "preact/hooks";
import { diagAdmin, diagChoose, diagStatus, type DiagStatus } from "../diagApi";
import { bytes, familyName, plural } from "../format";
import { isLocal, toast, useAsync } from "../store";
import { Empty, ErrorBox, Loading, PageHead, Pill, RefreshBar, Spinner, Time, useAction } from "../ui";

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

const words = (s: string) => s.replace(/[_-]/g, " ");

/** The switch for the whole server. */
function ServerSwitch({ on, onDone }: { on: boolean; onDone: () => void }) {
  const a = useAction();
  const set = () =>
    void a.run(async () => {
      await diagAdmin.setServer(!on);
      onDone();
    });
  return (
    <div class="card pad stack" data-testid="diag-server">
      <p>
        <Pill level={on ? "ok" : "neutral"}>{on ? "On" : "Off"}</Pill>{" "}
        {on ? "People are asked, and computers of accounts that said yes send." : "Nobody is asked and nothing is sent. What is already here stays for its 14 days."}
      </p>
      {a.error && <ErrorBox error={a.error} what="Could not change it" />}
      <div class="row">
        <button class="btn" data-testid="diag-server-switch" disabled={a.busy} onClick={set}>
          {a.busy && <Spinner />} {on ? "Switch off for the whole server" : "Switch on"}
        </button>
      </div>
    </div>
  );
}

/** What was reported cannot be listed: the switch is there all the same. */
function WithoutLists({ error, retry }: { error: unknown; retry: () => void }) {
  const s = useAsync(diagStatus, []);
  return (
    <>
      <PageHead title="Diagnostics" />
      {s.data?.available && <ServerSwitch on={s.data.server_on} onDone={s.reload} />}
      <ErrorBox error={error as Error} retry={retry} what="Could not read what was reported" />
    </>
  );
}

/** Administrator: the switch for the whole server, and what computers reported. */
export function DiagAdmin() {
  const [filter, setFilter] = useState({ computer: "", version: "", code: "" });
  const v = useAsync(() => diagAdmin.view(filter), [filter.computer, filter.version, filter.code]);
  const codes = useAsync(async () => [...new Set((await diagAdmin.view({})).groups.map((g) => g.code))].sort(), []);
  const d = v.data;
  if (v.error && !d) {
    if ((v.error as { status?: number }).status === 404)
      return (
        <>
          <PageHead title="Diagnostics" />
          <Empty title="This server has no diagnostics">
            <p>The module needs its own database. How to add it is in the documentation (docs/DEPLOY.md). Nothing is asked or sent until then.</p>
          </Empty>
        </>
      );
    return <WithoutLists error={v.error} retry={v.reload} />;
  }
  if (!d) return <Loading what="Reading the diagnostics…" />;
  const select = (key: keyof typeof filter, label: string, options: [string, string][]) => (
    <label class="field">
      {label}
      <select class="input" value={filter[key]} data-testid={"diag-filter-" + key} onChange={(e) => setFilter({ ...filter, [key]: (e.target as HTMLSelectElement).value })}>
        <option value="">All</option>
        {options.map(([val, text]) => (
          <option key={val} value={val}>
            {text}
          </option>
        ))}
      </select>
    </label>
  );
  return (
    <>
      <PageHead title="Diagnostics" sub="Which steps fail on the computers of accounts that said yes. Kept for 14 days.">
        <RefreshBar onRefresh={v.reload} loading={v.loading} updatedAt={v.updatedAt} />
      </PageHead>
      <ServerSwitch on={d.server_on} onDone={v.reload} />
      <div class="grid cols-3" style="margin-top:12px">
        {select("computer", "Computer", d.computers.map((c) => [c.id, c.account ? `${c.name} (${c.account})` : c.name]))}
        {select("version", "Version", d.versions.map((x) => [x, x]))}
        {select("code", "Error code", (codes.data ?? []).map((x) => [x, words(x)]))}
      </div>
      {v.error && <ErrorBox error={v.error} retry={v.reload} />}
      {d.groups.length === 0 ? (
        <Empty title="No events">
          <p>Nothing was reported{filter.computer || filter.version || filter.code ? " that matches the filter" : " in the last 14 days"}.</p>
        </Empty>
      ) : (
        <>
          <section class="block" aria-label="By error">
            <header>
              <h3>By error</h3>
            </header>
            <div class="card scroll-x">
              <table class="t stackable" data-testid="diag-groups">
                <thead>
                  <tr>
                    <th>Step</th>
                    <th>Error</th>
                    <th>Computers</th>
                    <th class="nowrap">Times</th>
                    <th>Versions</th>
                    <th>First seen</th>
                    <th>Last seen</th>
                  </tr>
                </thead>
                <tbody>
                  {d.groups.map((g) => (
                    <tr key={g.step + g.code}>
                      <td class="nm" data-label="Step">{words(g.step)}</td>
                      <td data-label="Error">{words(g.code)}</td>
                      <td data-label="Computers">{g.computers}</td>
                      <td data-label="Times">{g.count}</td>
                      <td data-label="Versions">{g.versions.join(", ")}
                        {g.version_count > g.versions.length && ` and ${g.version_count - g.versions.length} more`}</td>
                      <td data-label="First seen"><Time ms={g.first} /></td>
                      <td data-label="Last seen"><Time ms={g.last} /></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>
          <section class="block" aria-label="Single events">
            <header>
              <h3>Single events</h3>
              <span class="sub">The newest {plural(d.events.length, "event")}</span>
            </header>
            <div class="card scroll-x">
              <table class="t stackable" data-testid="diag-events">
                <thead>
                  <tr>
                    <th>Time</th>
                    <th>Computer</th>
                    <th>Step and error</th>
                    <th class="nowrap">Times</th>
                    <th>Details</th>
                  </tr>
                </thead>
                <tbody>
                  {d.events.map((e, i) => (
                    <tr key={i}>
                      <td data-label="Time"><Time ms={e.at} /></td>
                      <td data-label="Computer">
                        <span class="nm">{e.computer}</span> <span class="muted small">{e.account}</span>
                      </td>
                      <td data-label="Step and error">
                        {words(e.step)}: {words(e.code)}
                        {e.kind && ` (${words(e.kind)})`}
                      </td>
                      <td data-label="Times">{e.count}</td>
                      <td data-label="Details" class="muted small">
                        {[
                          e.version,
                          `${e.os} ${e.os_version} ${e.arch}`,
                          e.browser !== "none" && familyName(e.browser),
                          e.duration_ms > 0 && `${e.duration_ms} ms`,
                          e.files > 0 && `${e.files} files`,
                          e.bytes > 0 && bytes(e.bytes),
                          e.memory_mb > 0 && `memory ${e.memory_mb} MB`,
                        ]
                          .filter(Boolean)
                          .join(" · ")}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>
        </>
      )}
    </>
  );
}
