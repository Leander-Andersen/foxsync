import { useEffect, useState } from "preact/hooks";
import { absTime } from "../../format";
import { Email } from "../../email";
import { remote } from "../../store";
import type { AuditEntry } from "../../adminapi/audit";
import { Empty, ErrorBox, Loading, PageHead, Spinner, useAction } from "../../ui";

const adm = () => remote().admin;

export function Audit() {
  const [pages, setPages] = useState<AuditEntry[]>([]);
  const [next, setNext] = useState<string | null>(null);
  const [started, setStarted] = useState(false);
  const a = useAction();
  const load = async (before?: string) => {
    const r = await a.run(async () => adm().audit(before));
    if (r) {
      setPages((p) => (before ? [...p, ...r.entries] : r.entries));
      setNext(r.next_before);
    }
  };
  useEffect(() => {
    void load().then(() => setStarted(true));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  return (
    <>
      <PageHead title="Audit log" sub="Every admin action and enrollment decision, newest first.">
        <button class="btn" onClick={() => load()} disabled={a.busy}>
          Refresh
        </button>
      </PageHead>
      {a.error && <ErrorBox error={a.error} retry={() => load()} />}
      {!started && a.busy && <Loading what="Loading the log…" />}
      {started && pages.length === 0 && !a.error && <Empty title="The log is empty" />}
      {pages.length > 0 && (
        <div class="card scroll-x">
          <table class="t stackable" aria-label="Audit log">
            <thead>
              <tr>
                <th>When</th>
                <th class="col-mail">Who</th>
                <th>What</th>
                <th class="col-mail">Target</th>
              </tr>
            </thead>
            <tbody>
              {pages.map((e) => (
                <tr key={e.id}>
                  <td data-label="When" class="nowrap">
                    <time title={absTime(e.at)} dateTime={new Date(e.at).toISOString()}>
                      {absTime(e.at).slice(0, 19)}
                    </time>
                  </td>
                  <td data-label="Who">
                    {e.actor_email ? <Email value={e.actor_email} /> : "-"}
                  </td>
                  <td data-label="What">
                    <code>{e.action}</code>
                    {e.detail != null && <div class="muted small wrapany">{JSON.stringify(e.detail)}</div>}
                  </td>
                  <td data-label="Target" class={e.target?.includes("@") ? undefined : "wrapany"}>
                    <span class="small">{e.target?.includes("@") ? <Email value={e.target} /> : (e.target ?? "-")}</span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {next && (
        <p style="margin-top:12px">
          <button class="btn" disabled={a.busy} onClick={() => load(next)}>
            {a.busy && <Spinner />} Load older entries
          </button>
        </p>
      )}
    </>
  );
}
