// The pages of the diagnostics module (DESIGN section 101): the question (first setup and overview), the setting
// (Settings), and the administrator's page.
import type { ComponentChildren } from "preact";
import { useState } from "preact/hooks";
import { diagAdmin, diagChoose, diagStatus, type DiagStatus } from "../diagApi";
import { absTime, bytes, familyName, plural } from "../format";
import { isLocal, toast, useAsync } from "../store";
import { Empty, ErrorBox, Loading, PageHead, Pill, RefreshBar, Spinner, useAction } from "../ui";

function WhatIsSent() {
  return (
    <details data-testid="diag-what">
      <summary>What is sent?</summary>
      <p class="small">Only when something fails or is slow:</p>
      <ul class="small">
        <li>the time, and how often it happened</li>
        <li>the foxsync version; Windows or Linux, its version number and the processor type</li>
        <li>the browser family (Firefox, Waterfox, Chrome and so on)</li>
        <li>which step it was, and an error code from a fixed list</li>
        <li>how long it took, rounded numbers of files and bytes, and the memory foxsync used</li>
      </ul>
      <p class="small">
        Never error messages, profile or file names, folders, addresses, sites or keys. The administrator of your foxsync server sees it, with the name of the computer. It is deleted after 14 days, and at once when you turn this off.
      </p>
    </details>
  );
}

/** The two answers, equal and with nothing preselected. */
function Answers({ choice, onDone, big }: { choice: DiagStatus["choice"]; onDone: (s: DiagStatus) => void; big?: boolean }) {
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
    </>
  );
}

const asks = (s: DiagStatus) => s.available && s.server_on && !s.choice;

function Question({ onDone, heading }: { onDone: (s: DiagStatus) => void; heading?: boolean }) {
  const H = heading ? "h2" : "h3";
  return (
    <>
      <H>Help fix problems?</H>
      <p>When syncing or an update fails, foxsync can tell the administrator of your server which step failed and how often. One answer counts for your whole account, and you can change it in Settings.</p>
      <WhatIsSent />
      <Answers choice="" onDone={onDone} big={heading} />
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
      <Question heading onDone={() => setAnswered(true)} />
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

/** Administrator: the switch for the whole server, and what computers reported. */
export function DiagAdmin() {
  const [filter, setFilter] = useState({ computer: "", version: "", code: "" });
  const v = useAsync(() => diagAdmin.view(filter), [filter.computer, filter.version, filter.code]);
  const codes = useAsync(async () => [...new Set((await diagAdmin.view({})).groups.map((g) => g.code))].sort(), []);
  const a = useAction();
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
    return <ErrorBox error={v.error} retry={v.reload} />;
  }
  if (!d) return <Loading what="Reading the diagnostics…" />;
  const set = (on: boolean) =>
    void a.run(async () => {
      await diagAdmin.setServer(on);
      v.reload();
    });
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
      <div class="card pad stack" data-testid="diag-server">
        <p>
          <Pill level={d.server_on ? "ok" : "neutral"}>{d.server_on ? "On" : "Off"}</Pill>{" "}
          {d.server_on ? "People are asked, and computers of accounts that said yes send." : "Nobody is asked and nothing is sent. What is already here stays for its 14 days."}
        </p>
        {a.error && <ErrorBox error={a.error} what="Could not change it" />}
        <div class="row">
          <button class="btn" data-testid="diag-server-switch" disabled={a.busy} onClick={() => set(!d.server_on)}>
            {a.busy && <Spinner />} {d.server_on ? "Switch off for the whole server" : "Switch on"}
          </button>
        </div>
      </div>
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
                    <th>Times</th>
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
                      <td data-label="Versions">{g.versions.join(", ")}</td>
                      <td data-label="First seen">{absTime(g.first)}</td>
                      <td data-label="Last seen">{absTime(g.last)}</td>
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
                    <th>Times</th>
                    <th>Details</th>
                  </tr>
                </thead>
                <tbody>
                  {d.events.map((e, i) => (
                    <tr key={i}>
                      <td data-label="Time">{absTime(e.at)}</td>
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
