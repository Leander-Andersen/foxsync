// The administrator's page of the diagnostics module (DESIGN section 101): the switch for the whole server and what
// computers reported.
import { useState } from "preact/hooks";
import { diagAdmin, diagStatus } from "../../diagApi";
import { bytes, familyName, plural } from "../../format";
import { useAsync } from "../../store";
import { Empty, ErrorBox, Loading, PageHead, Pill, RefreshBar, Spinner, Time, useAction } from "../../ui";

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
