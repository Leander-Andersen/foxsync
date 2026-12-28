// The administrator's page of the diagnostics module (DESIGN section 101): the switch for the whole server and what
// computers reported.
import { useEffect, useState } from "preact/hooks";
import { diagAdmin, diagStatus, type DiagAccount, type DiagCounts, type DiagStep } from "../../diagApi";
import { adviceWords, codeWords, detailStepWords, kindWords, layerWords, resultWords, stepFacts, stepWords, systemWords, tookWords, untilWords } from "../../diagWords";
import { bytes, familyName, plural } from "../../format";
import { ListFoot, SearchBox } from "../../list";
import { useAsync } from "../../store";
import { Empty, ErrorBox, Loading, PageHead, Pill, RefreshBar, Spinner, Time, useAction } from "../../ui";
import { useFilters } from "./filters";

const KEYS = ["account", "computer", "level", "step", "version", "code", "q"] as const;
/** Syncs shown step by step. */
const RUNS = 10;
const STEP_FILTER = ["start", "key", "sync", "push", "pull", "apply", "first_transfer", "merge", "login", "update_check", "update_install", "scan", "upload", "download", "update_download", "update_place", "update_restart"];
/** Single events shown at once; the server answers with the newest 200. */
const PAGE = 50;
const MOST = 200;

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

const levelWords = (a: DiagAccount) => (a.level === "detailed" ? "Detailed until " + untilWords(a.until) : a.level === "errors" ? "Errors" : a.level === "off" ? "Off" : "Not answered");

/** Every account's level. Detailed can be asked for; only the person switches it on. */
function Levels({ accounts, onDone }: { accounts: DiagAccount[]; onDone: () => void }) {
  const a = useAction();
  const ask = (x: DiagAccount) =>
    void a.run(async () => {
      await diagAdmin.ask(x.id, !x.asked);
      onDone();
    });
  return (
    <section class="block" aria-label="Level per account">
      <header>
        <h3>Level per account</h3>
      </header>
      {a.error && <ErrorBox error={a.error} what="Could not change it" />}
      <div class="card wide">
        <table class="t" data-testid="diag-accounts" aria-label="Level per account">
          <thead>
            <tr>
              <th>Person</th>
              <th>Level</th>
              <th>Detailed</th>
            </tr>
          </thead>
          <tbody>
            {accounts.map((x) => (
              <tr key={x.id}>
                <td class="nm wrapany" data-label="Person">{x.name || x.email}</td>
                <td data-label="Level">{levelWords(x)}</td>
                <td data-label="Detailed">
                  {x.me ? (
                    <a href="#/settings">Your own: in Settings</a>
                  ) : x.level === "detailed" ? (
                    <span class="muted">On</span>
                  ) : (
                    <>
                      {x.asked > 0 && <span class="muted small">Asked, not answered. </span>}
                      <button class="btn sm" data-testid={"diag-ask-" + x.id} disabled={a.busy} onClick={() => ask(x)}>
                        {x.asked ? "Take the question back" : "Ask for Detailed"}
                      </button>
                    </>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

/** The newest syncs of the steps shown, each with its steps in order. */
function Timeline({ steps }: { steps: DiagStep[] }) {
  const runs = new Map<string, DiagStep[]>();
  for (const s of steps) {
    // a step of an update belongs to no sync
    const key = s.device_id + " " + (s.run || `${s.at}-${s.step}`);
    runs.set(key, [...(runs.get(key) ?? []), s]);
  }
  return (
    <section class="block" aria-label="Step by step" data-testid="diag-timeline">
      <header>
        <h3>Step by step</h3>
        <span class="sub">Detailed level, newest first. Choose a computer to see only its syncs.</span>
      </header>
      {[...runs.entries()].slice(0, RUNS).map(([key, all]) => {
        const list = [...all].sort((x, y) => x.seq - y.seq || x.at - y.at);
        const first = list[0]!;
        let found: DiagCounts | undefined;
        return (
          <div class="card pad stack" key={key}>
            <p>
              <strong>{first.computer}</strong> <span class="muted small wrapany">{first.account}</span> · <Time ms={first.at} />
              {first.browser !== "none" && " · " + familyName(first.browser)}
            </p>
            <ol class="diag-run">
              {list.map((s, i) => {
                if (s.step === "scan") found = s.found;
                return (
                  <li key={i}>
                    <strong>{detailStepWords(s.step)}</strong>
                    {s.layer !== "none" && ` (${layerWords(s.layer)})`}: {resultWords(s.result)}
                    {s.code && ", " + codeWords(s.code)}
                    <span class="small muted"> {stepFacts(s, found).join(" · ")}</span>
                  </li>
                );
              })}
            </ol>
          </div>
        );
      })}
    </section>
  );
}

/** Administrator: the switch for the whole server, and what computers reported. */
export function DiagAdmin() {
  const [filter, setFilter] = useFilters(KEYS);
  const [shown, setShown] = useState(PAGE);
  const chosen = KEYS.map((k) => filter[k]);
  useEffect(() => setShown(PAGE), chosen);
  const v = useAsync(() => diagAdmin.view(filter), chosen);
  const codes = useAsync(async () => [...new Set((await diagAdmin.view({})).groups.map((g) => g.code))].sort(), []);
  const d = v.data;
  if (v.error && !d) {
    if ((v.error as { status?: number }).status === 404)
      return (
        <>
          <PageHead title="Diagnostics" />
          <Empty title="This server has no diagnostics">
            <p>The module needs its own database, which whoever set up the server can add. Nothing is asked or sent until then.</p>
          </Empty>
        </>
      );
    return <WithoutLists error={v.error} retry={v.reload} />;
  }
  if (!d) return <Loading what="Reading the diagnostics…" />;
  const filtered = KEYS.some((k) => filter[k] !== "");
  const select = (key: (typeof KEYS)[number], label: string, options: [string, string][]) => (
    <label>
      {label}
      <select class="input" value={filter[key]} data-testid={"diag-filter-" + key} onChange={(e) => setFilter({ [key]: (e.target as HTMLSelectElement).value })}>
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
      <PageHead title="Diagnostics" sub="Problems that computers reported in the last 14 days, from people who agreed to send them.">
        <RefreshBar onRefresh={v.reload} loading={v.loading} updatedAt={v.updatedAt} />
      </PageHead>
      <ServerSwitch on={d.server_on} onDone={v.reload} />
      <div class="filters" style="margin-top:12px">
        <SearchBox label="Search computer or person" value={filter.q} onInput={(q) => setFilter({ q })} />
        {select("account", "Person", d.accounts.map((a) => [a.id, a.name || a.email]))}
        {select("level", "Level", [["off", "Off"], ["errors", "Errors"], ["detailed", "Detailed"]])}
        {select("step", "Step", STEP_FILTER.map((x) => [x, detailStepWords(x) === x ? stepWords(x) : detailStepWords(x)]))}
        {select("computer", "Computer", d.computers.map((c) => [c.id, c.account ? `${c.name} (${c.account})` : c.name]))}
        {select("version", "Version", d.versions.map((x) => [x, x]))}
        {select("code", "What happened", (codes.data ?? []).map((x) => [x, codeWords(x)]))}
      </div>
      {filtered && (
        <p class="row small">
          <button class="btn sm" onClick={() => setFilter({ account: "", computer: "", level: "", step: "", version: "", code: "", q: "" })}>
            Clear filters
          </button>
        </p>
      )}
      {v.error && <ErrorBox error={v.error} retry={v.reload} />}
      <Levels accounts={d.accounts} onDone={v.reload} />
      {d.steps.length > 0 && <Timeline steps={d.steps} />}
      {d.groups.length === 0 ? (
        <Empty title="No events">
          <p>Nothing was reported{filtered ? " that matches the filter" : " in the last 14 days"}.</p>
        </Empty>
      ) : (
        <>
          <section class="block" aria-label="By error">
            <header>
              <h3>By error</h3>
            </header>
            <div class="card wide">
              <table class="t" data-testid="diag-groups" aria-label="By error">
                <thead>
                  <tr>
                    <th>Step</th>
                    <th>What happened</th>
                    <th>What to do</th>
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
                      <td class="nm" data-label="Step">{stepWords(g.step)}</td>
                      <td data-label="What happened">{codeWords(g.code)}</td>
                      <td data-label="What to do" class="small">{adviceWords(g.code)}</td>
                      <td data-label="Computers">{g.computers}</td>
                      <td data-label="Times">{g.count}</td>
                      <td data-label="Versions">
                        {g.versions.join(", ")}
                        {g.version_count > g.versions.length && ` and ${g.version_count - g.versions.length} more`}
                      </td>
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
              <span class="sub">{d.events.length < MOST ? plural(d.events.length, "event") : `The newest ${MOST}`}, newest first</span>
            </header>
            <div class="card wide">
              <table class="t" data-testid="diag-events" aria-label="Single events">
                <thead>
                  <tr>
                    <th>Time</th>
                    <th>Computer</th>
                    <th>What happened</th>
                    <th>Times</th>
                    <th>Details</th>
                  </tr>
                </thead>
                <tbody>
                  {d.events.slice(0, shown).map((e, i) => (
                    <tr key={i}>
                      <td data-label="Time"><Time ms={e.at} /></td>
                      <td data-label="Computer">
                        <a class="nm" href={`#/admin/devices/${e.device_id}`}>
                          {e.computer}
                        </a>{" "}
                        <span class="muted small wrapany">{e.account}</span>
                      </td>
                      <td data-label="What happened">
                        {stepWords(e.step)}: {codeWords(e.code)}
                        {e.kind && ` (${kindWords(e.kind)})`}
                      </td>
                      <td data-label="Times">{e.count}</td>
                      <td data-label="Details" class="muted small">
                        {[
                          "foxsync " + e.version,
                          `${systemWords(e.os)} ${e.os_version === "0" ? "" : e.os_version}`.trim(),
                          e.arch !== "other" && e.arch,
                          e.browser !== "none" && familyName(e.browser),
                          e.duration_ms > 0 && "took " + tookWords(e.duration_ms),
                          e.files > 0 && plural(e.files, "file"),
                          e.bytes > 0 && bytes(e.bytes),
                          e.memory_mb > 0 && `${e.memory_mb} MB of memory`,
                        ]
                          .filter(Boolean)
                          .join(" · ")}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <ListFoot shown={Math.min(shown, d.events.length)} total={d.events.length} size={PAGE} onMore={shown < d.events.length ? () => setShown(shown + PAGE) : undefined} />
          </section>
        </>
      )}
    </>
  );
}
