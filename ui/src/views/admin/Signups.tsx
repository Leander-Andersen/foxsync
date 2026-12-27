import { useState } from "preact/hooks";
import { Email } from "../../email";
import { AccountPicker, ListFoot, SearchBox, useList } from "../../list";
import { remote, toast } from "../../store";
import type { AdminAccountRow, SignupRequest, SignupStatus } from "../../adminapi/accounts";
import { Dialog, Empty, ErrorBox, HoldButton, Loading, PageHead, Pill, Spinner, Time, useAction } from "../../ui";
import { once, useFilters } from "./filters";
import { recountSignups } from "./waiting";

const adm = () => remote().admin;
const PAGE = 50;
const STATUSES: [SignupStatus, string][] = [["pending", "Pending"], ["approved", "Approved"], ["denied", "Refused"], ["all", "All"]];

export function Signups() {
  const [filters, setF] = useFilters(["q", "status"] as const);
  const status = (STATUSES.some(([v]) => v === filters.status) ? filters.status : "pending") as SignupStatus;
  const list = useList<{ q: string; status: SignupStatus }, SignupRequest>((p, cursor) => adm().signupsPage({ ...p, q: p.q.trim(), limit: PAGE, cursor }), { q: filters.q, status });
  const rows = list.rows && once(list.rows, (s) => s.email);
  const [dlg, setDlg] = useState<null | { kind: "new" | "attach"; s: SignupRequest }>(null);
  const act = useAction();
  const [denials, setDenials] = useState(0); // new buttons after one failed
  const changed = () => {
    list.reload();
    recountSignups();
  };
  const deny = async (s: SignupRequest) => {
    const ok = await act.run(async () => {
      await adm().denySignup(s.email);
      return true;
    });
    if (ok) {
      toast(`${s.email} refused.`);
      changed();
    } else {
      setDenials((n) => n + 1);
      changed(); // somebody else may have decided it: the list says what is left
    }
  };
  return (
    <>
      <PageHead title="Sign-up requests" sub="People who signed in and ask for an account." />
      <div class="filters">
        <SearchBox label="Search email address" value={filters.q} onInput={(q) => setF({ q })} />
        <label>
          Show
          <select class="input" aria-label="Filter requests" value={status} onChange={(e) => setF({ status: (e.target as HTMLSelectElement).value })}>
            {STATUSES.map(([v, l]) => (
              <option key={v} value={v}>
                {l}
              </option>
            ))}
          </select>
        </label>
      </div>
      {list.error && <ErrorBox error={list.error} retry={list.reload} what="The requests could not be loaded" />}
      {act.error && <ErrorBox error={act.error} what="That did not work" />}
      {!rows && !list.error && <Loading what="Loading requests…" />}
      {rows && rows.length === 0 && !list.loading && !list.error && (
        <Empty title={filters.q ? "No request matches" : status === "pending" ? "No pending requests" : "Nothing to show"}>
          <p>{filters.q ? "Try part of the address, or clear the search." : "New requests appear here when someone signs in without an account and asks for access."}</p>
        </Empty>
      )}
      {rows && rows.length > 0 && (
        <>
          <div class="card wide">
            <table class="t signups" aria-label="Sign-up requests">
              <thead>
                <tr>
                  <th>Email address</th>
                  {/* every waiting request is "pending": the column would say nothing */}
                  {status !== "pending" && <th>Status</th>}
                  <th />
                </tr>
              </thead>
              <tbody>
                {rows.map((s) => (
                  <tr key={s.email}>
                    <td data-label="Email address">
                      <strong>
                        <Email value={s.email} />
                      </strong>
                      <div class="muted small">
                        asked <Time ms={s.created_at} />
                      </div>
                    </td>
                    {status !== "pending" && (
                    <td data-label="Status">
                      <Pill level={s.status === "pending" ? "warn" : s.status === "approved" ? "ok" : "bad"}>{s.status}</Pill>
                      {s.decided_by && (
                        <div class="muted small">
                          by <Email value={s.decided_by} /> <Time ms={s.decided_at} />
                        </div>
                      )}
                    </td>
                    )}
                    <td class="actions-cell">
                      {(s.status === "pending" || s.status === "denied") && (
                        <div class="row" style="gap:var(--s2)">
                          <button class="btn sm primary" onClick={() => setDlg({ kind: "new", s })}>
                            Approve as new account…
                          </button>
                          <button class="btn sm" onClick={() => setDlg({ kind: "attach", s })}>
                            Add to existing…
                          </button>
                          {s.status === "pending" && (
                            <HoldButton key={denials} class="sm" label="Hold to refuse" busyLabel="Refusing…" onDone={() => void deny(s)} />
                          )}
                        </div>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <ListFoot shown={rows.length} total={list.total} size={PAGE} busy={list.loading} onMore={list.next ? list.more : undefined} />
        </>
      )}
      {dlg && <ApproveDialog kind={dlg.kind} s={dlg.s} onClose={() => setDlg(null)} onDone={changed} />}
    </>
  );
}

function ApproveDialog({ kind, s, onClose, onDone }: { kind: "new" | "attach"; s: SignupRequest; onClose: () => void; onDone: () => void }) {
  const [name, setName] = useState("");
  const [acc, setAcc] = useState<AdminAccountRow | null>(null);
  const a = useAction();
  const ok = kind === "new" || acc !== null;
  const run = async () => {
    const done = await a.run(async () => {
      await adm().approveSignup(s.email, kind === "new" ? (name.trim() ? { name: name.trim() } : {}) : { account_id: acc!.id });
      return true;
    });
    if (done) {
      toast(kind === "new" ? `${s.email} now has a new account.` : `${s.email} attached.`);
      onDone();
      onClose();
    } else onDone(); // decided in another tab, perhaps: the list behind is loaded again
  };
  return (
    <Dialog
      title={kind === "new" ? `Approve ${s.email} as a new account` : `Add ${s.email} to an existing account`}
      label={kind === "new" ? "Approve as new account" : "Add to existing account"}
      onClose={() => !a.busy && onClose()}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            Cancel
          </button>
          <button class="btn primary" disabled={!ok || a.busy} onClick={run}>
            {a.busy && <Spinner />} {kind === "new" ? "Create account" : "Add address"}
          </button>
        </>
      }
    >
      <form
        class="stack"
        onSubmit={(e) => {
          e.preventDefault();
          if (ok && !a.busy) void run();
        }}
      >
        {kind === "new" ? (
          <label class="field">
            Account name (optional, defaults to the email address)
            <input class="input" value={name} maxLength={64} placeholder={s.email} onInput={(e) => setName((e.target as HTMLInputElement).value)} />
          </label>
        ) : (
          <>
            {acc ? (
              <p class="picked">
                <span>
                  Account: <strong>{acc.name}</strong> <span class="muted small wrapany">{acc.identities.join(", ")}</span>
                </span>
                <button type="button" class="btn sm" onClick={() => setAcc(null)}>
                  Choose another
                </button>
              </p>
            ) : (
              <AccountPicker onPick={setAcc} />
            )}
            <p class="muted small">This email address will sign in to that account and see everything in it.</p>
          </>
        )}
        {a.error && <ErrorBox error={a.error} />}
      </form>
    </Dialog>
  );
}
