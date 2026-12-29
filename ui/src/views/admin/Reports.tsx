// Admin > Problem reports (design section 122). What people and their computers wrote is shown as text only.
import { useEffect, useState } from "preact/hooks";
import type { ReportRow } from "../../adminapi/reports";
import { remote, toast, useAsync } from "../../store";
import { Banner, Empty, ErrorBox, HoldButton, Loading, PageHead, Pill, Time, useAction } from "../../ui";

let count = 0;
const subs = new Set<(n: number) => void>();
function recount(): void {
  remote()
    .admin.problemReports()
    .then((p) => {
      count = p.reports.filter((r) => !r.done).length;
      subs.forEach((f) => f(count));
    })
    .catch(() => {});
}
/** How many reports are open, for the number in the admin menu. */
export function useOpenReports(page: string): number {
  const [n, setN] = useState(count);
  useEffect(() => {
    subs.add(setN);
    setN(count);
    return () => void subs.delete(setN);
  }, []);
  useEffect(() => recount(), [page]);
  return n;
}

const State = ({ done }: { done: boolean }) => <Pill level={done ? "ok" : "warn"}>{done ? "Done" : "Open"}</Pill>;

export function Reports() {
  const list = useAsync(() => remote().admin.problemReports(), []);
  const act = useAction();
  return (
    <>
      <PageHead title="Problem reports" sub="What people sent with “Report a problem”. Kept 90 days." />
      {list.error && <ErrorBox error={list.error} retry={list.reload} />}
      {!list.data ? (
        !list.error && <Loading />
      ) : (
        <>
          <label class="check report-mail">
            <input
              type="checkbox"
              checked={list.data.mail}
              disabled={act.busy}
              onChange={(e) => {
                const on = e.currentTarget.checked;
                void act.run(async () => {
                  await remote().admin.reportMail(on);
                  list.reload();
                });
              }}
            />{" "}
            Mail the administrators when a report arrives (its number and version only)
          </label>
          {!list.data.mail_ready && <p class="muted small">No mail server is set up, so no mail goes out.</p>}
          {act.error && <ErrorBox error={act.error} />}
          {list.data.reports.length === 0 ? (
            <Empty title="No problem reports" />
          ) : (
            <div class="card wide">
              <table class="t signups" aria-label="Problem reports">
                <thead>
                  <tr>
                    <th>Report</th>
                    <th>State</th>
                    <th>Sent</th>
                    <th>Account and computer</th>
                    <th>Version</th>
                    <th>What went wrong</th>
                  </tr>
                </thead>
                <tbody>
                  {list.data.reports.map((r) => (
                    <tr key={r.number}>
                      <td data-label="Report">
                        <a class="mono" href={"#/admin/reports/" + r.number}>
                          {r.number}
                        </a>
                      </td>
                      <td data-label="State">
                        <State done={r.done} />
                      </td>
                      <td data-label="Sent">
                        <Time ms={r.at} />
                      </td>
                      <td data-label="Account and computer" class="wrapany">
                        {r.account} · {r.device}
                      </td>
                      <td data-label="Version">{r.version}</td>
                      <td data-label="What went wrong" class="wrapany">
                        {r.words}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </>
  );
}

type Doc = Record<string, unknown>;
const text = (v: unknown): string => (v === undefined || v === null || v === "" ? "" : typeof v === "object" ? JSON.stringify(v) : String(v));
const human = (k: string) => k.replaceAll("_", " ").replace(/^./, (c) => c.toUpperCase());

function Pairs({ of }: { of: Doc }) {
  return (
    <dl class="kv">
      {Object.entries(of)
        .filter(([, v]) => text(v) !== "")
        .map(([k, v]) => (
          <>
            <dt>{human(k)}</dt>
            <dd class="wrapany">{text(v)}</dd>
          </>
        ))}
    </dl>
  );
}

/** Every part of a report, in the order it came: the person's words first, then the state, then the log in time order. */
function Readable({ body }: { body: string }) {
  let doc: Doc;
  try {
    doc = JSON.parse(body) as Doc;
  } catch {
    return <pre class="report-text">{body}</pre>;
  }
  const simple: Doc = {};
  const blocks: [string, unknown][] = [];
  for (const [k, v] of Object.entries(doc)) {
    if (k === "format" || k === "log" || k === "doctor") continue;
    if (v !== null && typeof v === "object") blocks.push([k, v]);
    else simple[k] = v;
  }
  const log = Array.isArray(doc.log) ? doc.log.map(text) : [];
  // of the doctor's checks the ones that found something are shown; the rest is a number (all of it is in the download)
  const checks = Array.isArray(doc.doctor) ? (doc.doctor as Doc[]) : [];
  const found = checks.filter((c) => c.status !== "PASS");
  const fine = checks.length - found.length;
  return (
    <>
      <section class="card pad report-part">
        <Pairs of={simple} />
      </section>
      <section class="card pad report-part" aria-label="Checks">
        <h2>What its checks found</h2>
        {found.map((x, i) => (
          <Pairs key={i} of={x} />
        ))}
        <p class="muted small">{found.length ? `${fine} other checks were fine.` : checks.length ? `Nothing: all ${fine} checks were fine.` : "The checks did not run."}</p>
      </section>
      <section class="card pad report-part" aria-label="Log">
        <h2>Log around that time</h2>
        {log.length ? <pre class="report-text report-log">{log.join("\n")}</pre> : <p class="muted">No lines in that time.</p>}
      </section>
      {blocks
        .filter(([, v]) => !Array.isArray(v) || v.length > 0)
        .map(([k, v]) => (
          <section class="card pad report-part" key={k} aria-label={human(k)}>
            <h2>{human(k)}</h2>
            {Array.isArray(v) ? v.map((x, i) => <Pairs key={i} of={x && typeof x === "object" ? (x as Doc) : { value: x }} />) : <Pairs of={v as Doc} />}
          </section>
        ))}
    </>
  );
}

export function ReportPage({ number }: { number: string }) {
  const one = useAsync(() => remote().admin.problemReport(number), [number]);
  const act = useAction();
  const r: ReportRow | undefined = one.data?.report;
  const save = () => {
    const url = URL.createObjectURL(new Blob([one.data!.body], { type: "application/json" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = `foxsync-report-${number}.json`;
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };
  return (
    <>
      <PageHead title={`Report ${number}`} crumbs={[{ label: "Problem reports", href: "#/admin/reports" }, { label: number }]} />
      {one.error && <ErrorBox error={one.error} />}
      {!r ? (
        !one.error && <Loading />
      ) : (
        <>
          <p>
            <State done={r.done} /> <Time ms={r.at} exact /> · {r.account} · {r.device} · foxsync {r.version}
          </p>
          <div class="btns report-acts">
            <button class="btn primary" disabled={act.busy} onClick={() => act.run(async () => (await remote().admin.reportDone(number, !r.done), one.reload(), recount()))}>
              {r.done ? "Open it again" : "Mark as done"}
            </button>
            <button class="btn" onClick={save}>
              Download
            </button>
            <HoldButton
              class="danger"
              label="Hold to delete"
              busyLabel="Deleting…"
              onDone={() =>
                void act.run(async () => {
                  await remote().admin.reportDelete(number);
                  toast(`Report ${number} is deleted.`);
                  location.hash = "#/admin/reports";
                })
              }
            />
          </div>
          {act.error && <ErrorBox error={act.error} />}
          {!one.data!.body && <Banner level="warn" title="The report is empty" />}
          <Readable body={one.data!.body} />
        </>
      )}
    </>
  );
}
