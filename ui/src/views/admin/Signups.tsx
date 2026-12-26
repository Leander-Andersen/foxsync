import { useState } from "preact/hooks";
import { Email } from "../../email";
import { remote, toast, useAsync } from "../../store";
import type { AdminAccountRow, SignupRequest } from "../../adminapi/accounts";
import { Dialog, Empty, ErrorBox, Loading, PageHead, Pill, Spinner, Time, useAction } from "../../ui";

const adm = () => remote().admin;

type SFilter = "pending" | "approved" | "denied" | "all";
export function Signups() {
  const [f, setF] = useState<SFilter>("pending");
  const q = useAsync(() => adm().signups(f), [f]);
  const accounts = useAsync(() => adm().accounts(), []);
  const [dlg, setDlg] = useState<null | { kind: "new" | "attach"; s: SignupRequest }>(null);
  const act = useAction();
  const deny = async (s: SignupRequest) => {
    const ok = await act.run(async () => {
      await adm().denySignup(s.email);
      return true;
    });
    if (ok) {
      toast(`${s.email} denied.`);
      q.reload();
    }
  };
  return (
    <>
      <PageHead title="Sign-up requests" sub="People who passed the login but have no account yet.">
        <label class="row small">
          Show
          <select class="input" aria-label="Filter requests" value={f} onChange={(e) => setF((e.target as HTMLSelectElement).value as SFilter)}>
            <option value="pending">Pending</option>
            <option value="approved">Approved</option>
            <option value="denied">Denied</option>
            <option value="all">All</option>
          </select>
        </label>
      </PageHead>
      {q.error && <ErrorBox error={q.error} retry={q.reload} />}
      {act.error && <ErrorBox error={act.error} what="That did not work" />}
      {q.loading && !q.data && <Loading what="Loading requests…" />}
      {q.data && q.data.length === 0 && (
        <Empty title={f === "pending" ? "No pending requests" : "Nothing to show"}>
          <p>New requests appear here when someone signs in without an account and asks for access.</p>
        </Empty>
      )}
      {q.data && q.data.length > 0 && (
        <div class="card scroll-x">
          <table class="t stackable" aria-label="Sign-up requests">
            <thead>
              <tr>
                <th class="col-mail">Email</th>
                <th>Asked</th>
                <th>Status</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {q.data.map((s) => (
                <tr key={s.email}>
                  <td data-label="Email">
                    <strong>
                      <Email value={s.email} />
                    </strong>
                  </td>
                  <td data-label="Asked">
                    <Time ms={s.created_at} />
                  </td>
                  <td data-label="Status">
                    <Pill level={s.status === "pending" ? "warn" : s.status === "approved" ? "ok" : "bad"}>{s.status}</Pill>
                    {s.decided_by && (
                      <div class="muted small">
                        by <Email value={s.decided_by} /> <Time ms={s.decided_at} />
                      </div>
                    )}
                  </td>
                  <td>
                    {(s.status === "pending" || s.status === "denied") && (
                      <div class="row" style="gap:var(--s2)">
                        <button class="btn sm primary" onClick={() => setDlg({ kind: "new", s })}>
                          Approve as new account…
                        </button>
                        <button class="btn sm" onClick={() => setDlg({ kind: "attach", s })}>
                          Attach to existing…
                        </button>
                        {s.status === "pending" && (
                          <button class="btn sm danger" disabled={act.busy} onClick={() => deny(s)}>
                            Deny
                          </button>
                        )}
                      </div>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {dlg && <ApproveDialog kind={dlg.kind} s={dlg.s} accounts={accounts.data ?? []} onClose={() => setDlg(null)} onDone={q.reload} />}
    </>
  );
}

function ApproveDialog({ kind, s, accounts, onClose, onDone }: { kind: "new" | "attach"; s: SignupRequest; accounts: AdminAccountRow[]; onClose: () => void; onDone: () => void }) {
  const [name, setName] = useState("");
  const [acc, setAcc] = useState("");
  const a = useAction();
  const ok = kind === "new" || acc !== "";
  const run = async () => {
    const done = await a.run(async () => {
      await adm().approveSignup(s.email, kind === "new" ? (name.trim() ? { name: name.trim() } : {}) : { account_id: acc });
      return true;
    });
    if (done) {
      toast(kind === "new" ? `${s.email} now has a new account.` : `${s.email} attached.`);
      onDone();
      onClose();
    }
  };
  return (
    <Dialog
      title={kind === "new" ? `Approve ${s.email} as a new account` : `Attach ${s.email} to an existing account`}
      label={kind === "new" ? "Approve as new account" : "Attach to existing account"}
      onClose={() => !a.busy && onClose()}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            Cancel
          </button>
          <button class="btn primary" disabled={!ok || a.busy} onClick={run}>
            {a.busy && <Spinner />} {kind === "new" ? "Create account" : "Attach email"}
          </button>
        </>
      }
    >
      <div class="stack">
        {kind === "new" ? (
          <label class="field">
            Account name (optional, defaults to the email)
            <input class="input" value={name} maxLength={64} placeholder={s.email} onInput={(e) => setName((e.target as HTMLInputElement).value)} />
          </label>
        ) : (
          <>
            <label class="field">
              Account
              <select class="input" value={acc} onChange={(e) => setAcc((e.target as HTMLSelectElement).value)}>
                <option value="">Choose an account…</option>
                {accounts.map((x) => (
                  <option key={x.id} value={x.id}>
                    {x.name} ({x.identities.join(", ") || "no emails"})
                  </option>
                ))}
              </select>
            </label>
            <p class="muted small">This email will sign in to that account and see everything in it.</p>
          </>
        )}
        {a.error && <ErrorBox error={a.error} />}
      </div>
    </Dialog>
  );
}
