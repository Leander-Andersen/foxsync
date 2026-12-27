import { familyName } from "./format";
import { useEffect } from "preact/hooks";
import { clearFinished, isActive, removeItem, retryItem, syncQueue, useQueue } from "./queue";
import { Pill, Spinner } from "./ui";

/** The "Adding profiles" queue (queue.ts), shown at the top of every page of the local app while it has items. */
export function QueuePanel() {
  const q = useQueue();
  // read the agent's queue when the page opens (a reload keeps the list and its progress)
  useEffect(() => void syncQueue(), []);
  if (q.length === 0) return null;
  const active = q.filter(isActive).length;
  const failed = q.filter((i) => i.state === "failed").length;
  return (
    <section class="queue" aria-label="Adding profiles to browsers" data-testid="queue">
      <header>
        <strong>{active ? `Adding profiles: ${active} left` : failed ? (failed === 1 ? "1 profile could not be added" : `${failed} profiles could not be added`) : "Adding profiles: finished"}</strong>
        {q.length > active && (
          <button class="btn sm ghost" data-testid="queue-clear" onClick={clearFinished}>
            Dismiss finished
          </button>
        )}
      </header>
      <ul>
        {q.map((i) => (
          <li key={i.id} data-state={i.state} data-testid="queue-item">
            <div class="qmain">
              <span class="qname">
                {i.name} <span class="muted">in {familyName(i.family)}</span>
              </span>
              <span class="qstate">
                {i.state === "waiting" && <Pill level="neutral">Waiting</Pill>}
                {i.state === "working" && (
                  <span class="row small">
                    <Spinner label="Working" /> Working
                  </span>
                )}
                {i.state === "done" && <Pill level="ok">Done</Pill>}
                {i.state === "failed" && <Pill level="bad">Failed</Pill>}
              </span>
              <span class="qbtns">
                {i.state === "failed" && (
                  <button class="btn sm" onClick={() => retryItem(i.id)}>
                    Try again
                  </button>
                )}
                {i.state === "waiting" && (
                  <button class="btn sm ghost" onClick={() => removeItem(i.id)} aria-label={`Cancel adding ${i.name} to ${familyName(i.family)}`}>
                    Cancel
                  </button>
                )}
                {(i.state === "done" || i.state === "failed") && (
                  <button class="btn sm ghost" onClick={() => removeItem(i.id)} aria-label={`Dismiss ${i.name} in ${familyName(i.family)}`}>
                    Dismiss
                  </button>
                )}
              </span>
            </div>
            {i.state === "working" && <div class="small muted qline">{i.line}</div>}
            {i.state === "failed" && <div class="small qerr">{i.error}</div>}
            {i.state === "done" &&
              (i.notes ?? []).map((n) => (
                <div key={n} class="small muted" data-testid="queue-note">
                  {n}
                </div>
              ))}
          </li>
        ))}
      </ul>
    </section>
  );
}
