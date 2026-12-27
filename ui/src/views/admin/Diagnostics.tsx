// The administrator's page of the diagnostics module (DESIGN section 101): the switch for the whole server and what
// computers reported.
import { useEffect, useState } from "preact/hooks";
import { diagAdmin, diagStatus } from "../../diagApi";
import { adviceWords, codeWords, kindWords, stepWords, systemWords, tookWords } from "../../diagWords";
import { bytes, familyName, plural } from "../../format";
import { ListFoot, SearchBox } from "../../list";
import { useAsync } from "../../store";
import { Empty, ErrorBox, Loading, PageHead, Pill, RefreshBar, Spinner, Time, useAction } from "../../ui";
import { useFilters } from "./filters";

const KEYS = ["computer", "version", "code", "q"] as const;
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

/** Administrator: the switch for the whole server, and what computers reported. */
export function DiagAdmin() {
  const [filter, setFilter] = useFilters(KEYS);
  const [shown, setShown] = useState(PAGE);
  useEffect(() => setShown(PAGE), [filter.computer, filter.version, filter.code, filter.q]);
  const v = useAsync(() => diagAdmin.view(filter), [filter.computer, filter.version, filter.code, filter.q]);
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
        {select("computer", "Computer", d.computers.map((c) => [c.id, c.account ? `${c.name} (${c.account})` : c.name]))}
        {select("version", "Version", d.versions.map((x) => [x, x]))}
        {select("code", "What happened", (codes.data ?? []).map((x) => [x, codeWords(x)]))}
      </div>
      {filtered && (
        <p class="row small">
          <button class="btn sm" onClick={() => setFilter({ computer: "", version: "", code: "", q: "" })}>
            Clear filters
          </button>
        </p>
      )}
      {v.error && <ErrorBox error={v.error} retry={v.reload} />}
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
