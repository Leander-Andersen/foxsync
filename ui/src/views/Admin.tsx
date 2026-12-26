import { useEffect, useState } from "preact/hooks";
import { DiagAdmin } from "./Diagnostics";
import { absTime, bytes, plural, ENROLL_CODE_MINUTES, OPEN_APP } from "../format";
import { quotaBytes } from "../errors";
import { fingerprint } from "../fingerprint";
import { go, remote, toast, useAsync } from "../store";
import type { AdminAccount, AdminAccountRow, AdminEntry, AuditEntry, Enrollment, SignupRequest, UpdateChannel } from "../types";
import { Banner, Crumbs, ConfirmDialog, Dialog, Empty, ErrorBox, IconChevron, Loading, PageHead, Pill, Spinner, Time, useAction } from "../ui";
import { KeyId } from "./Account";
import { Retention } from "./Retention";
import { UpdateControl } from "./UpdateControl";

const adm = () => remote().admin;

const TABS: [string, string][] = [
  ["accounts", "Accounts"],
  ["signups", "Sign-up requests"],
  ["retention", "Backup retention"],
  ["updates", "Updates"],
  ["admins", "Admins"],
  ["enrollments", "Pending codes"],
  ["audit", "Audit log"],
  ["diagnostics", "Diagnostics"],
];

export function Admin({ parts }: { parts: string[] }) {
  const page = parts[1] ?? "accounts";
  let view;
  switch (page) {
    case "accounts":
      view = parts[2] ? <AccountDetail id={parts[2]} /> : <AccountsList />;
      break;
    case "signups":
      view = <Signups />;
      break;
    case "retention":
      view = <Retention />;
      break;
    case "updates":
      view = <UpdateControl />;
      break;
    case "admins":
      view = <Admins />;
      break;
    case "enrollments":
      view = <Codes />;
      break;
    case "audit":
      view = <Audit />;
      break;
    case "diagnostics":
      view = <DiagAdmin />;
      break;
    default:
      view = (
        <Empty title="Nothing here">
          <p>
            <a href="#/admin">Back to the admin section</a>
          </p>
        </Empty>
      );
  }
  return (
    <>
      <div class="tabs" role="tablist" aria-label="Administration">
        {TABS.map(([k, label]) => (
          <button key={k} role="tab" aria-selected={page === k} onClick={() => go("/admin/" + k)}>
            {label}
          </button>
        ))}
      </div>
      {view}
    </>
  );
}

const Emails = ({ list }: { list: string[] }) => (
  <>
    {list.length === 0 ? (
      <span class="muted">none</span>
    ) : (
      list.map((e) => (
        <div key={e} class="wrapany">
          {e}
        </div>
      ))
    )}
  </>
);

// ---------------------------------------------------------------- accounts
function AccountsList() {
  const q = useAsync(() => adm().accounts(), []);
  return (
    <>
      <PageHead title="Accounts" sub="Every account on this server. Metadata only: contents are end-to-end encrypted.">
        <button class="btn" onClick={q.reload} disabled={q.loading}>
          {q.loading && <Spinner label="Refreshing" />} Refresh
        </button>
      </PageHead>
      {q.error && <ErrorBox error={q.error} retry={q.reload} />}
      {q.loading && !q.data && <Loading what="Loading accounts…" />}
      {q.data && q.data.length === 0 && <Empty title="No accounts yet" />}
      {q.data && q.data.length > 0 && (
        <div class="card scroll-x">
          <table class="t stackable rows" aria-label="Accounts">
            <thead>
              <tr>
                <th>Account</th>
                <th>Emails</th>
                <th>Devices</th>
                <th>Profiles</th>
                <th>Size</th>
                <th>Last seen</th>
                <th>Channel</th>
                <th>State</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {q.data.map((a: AdminAccountRow) => (
                <tr key={a.id} class="clickable" data-testid="account-row">
                  <td data-label="Account">
                    <a class="stretch" href={`#/admin/accounts/${a.id}`} title="Open this account">
                      <strong>{a.name}</strong>
                    </a>
                  </td>
                  <td data-label="Emails">
                    <Emails list={a.identities} />
                  </td>
                  <td data-label="Devices">{a.device_count}</td>
                  <td data-label="Profiles">{a.profile_count}</td>
                  <td data-label="Size">{bytes(a.bytes)}</td>
                  <td data-label="Last seen">
                    <Time ms={a.last_seen_at} />
                  </td>
                  <td data-label="Channel" data-testid="account-channel-cell">
                    {a.update_channel ? <Pill level="info">{a.update_channel}</Pill> : <span class="muted small">server</span>}
                  </td>
                  <td data-label="State">{a.disabled_at ? <Pill level="bad">Disabled</Pill> : <span class="muted small">Active</span>}</td>
                  <td class="chev-cell">
                    <IconChevron class="chev" />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </>
  );
}

const GIB = 1024 ** 3;

/** Per-account storage limit: shows use against the limit, sets an override in GB, or goes back to the default. */
function QuotaEditor({ a, onSaved }: { a: AdminAccount; onSaved: () => void }) {
  const def = a.quota_default_bytes ?? 20 * GIB;
  const cur = a.quota_bytes ?? null;
  const [gb, setGb] = useState(cur === null ? "" : String(+(cur / GIB).toFixed(2)));
  const act = useAction();
  const n = gb.trim() === "" ? null : Number(gb);
  const valid = n === null || (Number.isFinite(n) && n >= 0 && n <= 1024 * 1024);
  const save = async (bytes: number | null) => {
    const ok = await act.run(async () => {
      await adm().setQuota(a.id, bytes);
      return true;
    });
    if (ok) {
      toast(bytes === null ? "Storage limit set back to the default." : "Storage limit saved.");
      if (bytes === null) setGb("");
      onSaved();
    }
  };
  return (
    <section class="block" aria-label="Storage limit" data-testid="quota-editor">
      <header>
        <h2>Storage limit</h2>
        <span class="sub">Stored (encrypted) data of this account</span>
      </header>
      <div class="card pad">
        <p>
          Using <strong>{quotaBytes(a.used_bytes ?? 0)}</strong> of <strong>{quotaBytes(cur ?? def)}</strong>
          {cur === null ? <span class="muted small"> (the default)</span> : <span class="muted small"> (set for this account; the default is {quotaBytes(def)})</span>}
        </p>
        <div class="row" style="margin-top:var(--s3)">
          <label class="sr" for="quota-gb">
            Storage limit in GB
          </label>
          <input id="quota-gb" class="input" type="number" min="0" step="any" placeholder={String(+(def / GIB).toFixed(2))} value={gb} style="max-width:160px" onInput={(e) => setGb((e.target as HTMLInputElement).value)} />
          <span class="muted">GB</span>
          <button class="btn primary" disabled={!valid || act.busy} onClick={() => save(n === null ? null : Math.round(n * GIB))}>
            {n === null ? "Use the default" : "Save limit"}
          </button>
          {cur !== null && (
            <button class="btn" disabled={act.busy} onClick={() => save(null)}>
              Back to default
            </button>
          )}
        </div>
        {act.error && <ErrorBox error={act.error} what="Could not save the limit" />}
      </div>
    </section>
  );
}

/** Per-account update channel for testing: main, beta, or follow the server (administrators only). */
function ChannelEditor({ a, onSaved }: { a: AdminAccount; onSaved: () => void }) {
  const cur = a.update_channel ?? null;
  const [pick, setPick] = useState<string>(cur ?? "");
  const act = useAction();
  const save = async (c: UpdateChannel | null) => {
    const ok = await act.run(async () => {
      await adm().setAccountChannel(a.id, c);
      return true;
    });
    if (ok) {
      toast(c === null ? "This account follows the server's channel." : `This account now follows the ${c} channel.`);
      onSaved();
    }
  };
  return (
    <section class="block" aria-label="Update channel" data-testid="channel-editor">
      <header>
        <h2>Update channel</h2>
        <span class="sub">For testing a build on one account</span>
      </header>
      <div class="card pad">
        <p data-testid="account-channel-now">
          {cur === null ? "Follows the server's channel (set under Updates)." : `Set for this account by the administrator: ${cur}.`}
        </p>
        <div class="row" style="margin-top:var(--s3)">
          <label class="sr" for="account-channel">
            Update channel of this account
          </label>
          <select id="account-channel" class="input" style="max-width:24em" value={pick} onChange={(e) => setPick((e.target as HTMLSelectElement).value)} data-testid="account-channel-pick">
            <option value="">Server default</option>
            <option value="main">Main: the newest release</option>
            <option value="beta">Beta: the newest release or test build</option>
          </select>
          <button class="btn primary" disabled={act.busy || pick === (cur ?? "")} onClick={() => save(pick === "" ? null : (pick as UpdateChannel))} data-testid="account-channel-save">
            Save channel
          </button>
        </div>
        {act.error && <ErrorBox error={act.error} what="Could not save the channel" />}
      </div>
    </section>
  );
}

function AccountDetail({ id }: { id: string }) {
  const q = useAsync(() => adm().account(id), [id]);
  const [dlg, setDlg] = useState<null | "merge" | "disable">(null);
  const [revoke, setRevoke] = useState<AdminAccount["devices"][number] | null>(null);
  const [detach, setDetach] = useState<string | null>(null);
  const [resetKey, setResetKey] = useState<string | null>(null);
  const [email, setEmail] = useState("");
  const act = useAction();
  if (q.error && !q.data)
    return (
      <>
        <Crumbs items={[{ label: "Admin", href: "#/admin" }, { label: "Accounts", href: "#/admin/accounts" }, { label: "Account" }]} />
        <ErrorBox error={q.error} retry={q.reload} />
      </>
    );
  if (!q.data) return <Loading what="Loading the account…" />;
  const a = q.data;
  const disabled = a.disabled_at !== null;
  const attach = async () => {
    const ok = await act.run(async () => {
      await adm().attachEmail(a.id, email.trim());
      return true;
    });
    if (ok) {
      toast(`${email.trim()} attached.`);
      setEmail("");
      q.reload();
    }
  };
  const toggle = async () => {
    const ok = await act.run(async () => {
      await adm().setDisabled(a.id, false);
      return true;
    });
    if (ok) {
      toast(`${a.name} enabled.`);
      q.reload();
    }
  };
  const liveDevs = a.devices.filter((d) => !d.revoked_at);
  return (
    <>
      <PageHead title={a.name} crumbs={[{ label: "Admin", href: "#/admin" }, { label: "Accounts", href: "#/admin/accounts" }, { label: a.name }]} sub={<>Created {absTime(a.created_at).slice(0, 10)}. Id <code>{a.id}</code></>}>
        {disabled ? <Pill level="bad">Disabled</Pill> : <span class="muted small">Active</span>}
        {disabled ? (
          <button class="btn" onClick={toggle} disabled={act.busy}>
            Enable account
          </button>
        ) : (
          <button class="btn danger" onClick={() => setDlg("disable")}>
            Disable account…
          </button>
        )}
        <button class="btn" onClick={() => setDlg("merge")}>
          Merge another account into this one…
        </button>
      </PageHead>
      {act.error && <ErrorBox error={act.error} what="That did not work" />}

      <section class="block" aria-label="Emails">
        <header>
          <h2>Emails</h2>
          <span class="sub">Each one signs in to this account</span>
        </header>
        <div class="card pad">
          <ul class="plain">
            {a.identities.map((i) => (
              <li key={i.email} class="row" style="padding:4px 0">
                <span class="wrapany">{i.email}</span>
                <span class="muted small">last login <Time ms={i.last_login_at} /></span>
                <span class="right">
                  <button class="btn sm danger" onClick={() => setDetach(i.email)}>
                    Detach…
                  </button>
                </span>
              </li>
            ))}
          </ul>
          <div class="row" style="margin-top:var(--s3)">
            <label class="sr" for="attach-email">
              Email to attach
            </label>
            <input id="attach-email" class="input" type="email" placeholder="name@example.org" value={email} style="max-width:320px" onInput={(e) => setEmail((e.target as HTMLInputElement).value)} onKeyDown={(e) => e.key === "Enter" && email.trim() && attach()} />
            <button class="btn primary" disabled={!email.trim() || act.busy} onClick={attach}>
              Attach email
            </button>
          </div>
        </div>
      </section>

      <QuotaEditor a={a} onSaved={q.reload} />
      <ChannelEditor a={a} onSaved={q.reload} />

      <section class="block" aria-label="Devices">
        <header>
          <h2>Devices</h2>
          <span class="sub">{plural(liveDevs.length, "active device")}</span>
        </header>
        {a.devices.length === 0 ? (
          <p class="muted">No devices.</p>
        ) : (
          <div class="card scroll-x">
            <table class="t stackable">
              <thead>
                <tr>
                  <th>Device</th>
                  <th>Added</th>
                  <th>Last seen</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {a.devices.map((d) => (
                  <tr key={d.id}>
                    <td data-label="Device">
                      <strong>{d.name}</strong> {d.revoked_at && <Pill level="neutral">Revoked</Pill>}
                    </td>
                    <td data-label="Added">
                      <Time ms={d.created_at} />
                    </td>
                    <td data-label="Last seen">
                      <Time ms={d.last_seen_at} />
                    </td>
                    <td>
                      {!d.revoked_at && (
                        <button class="btn sm danger" onClick={() => setRevoke(d)}>
                          Revoke…
                        </button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section class="block" aria-label="Profiles and keys">
        <header>
          <h2>Profiles and keys</h2>
          <span class="sub">Names and sizes only</span>
        </header>
        <div class="card pad">
          <dl class="kv">
            <dt>Profiles</dt>
            <dd>
              {a.profiles.filter((p) => !p.deleted_at).length === 0 ? (
                <span class="muted">none</span>
              ) : (
                a.profiles
                  .filter((p) => !p.deleted_at)
                  .map((p) => (
                    <div key={p.id}>
                      {p.name} {p.key_id && <span class="muted small">key <KeyId id={p.key_id} /></span>}
                    </div>
                  ))
              )}
            </dd>
            {a.profiles.some((p) => p.deleted_at) && (
              <>
                <dt>Deleted profiles</dt>
                <dd data-testid="admin-deleted">
                  {a.profiles
                    .filter((p) => p.deleted_at)
                    .map((p) => (
                      <div key={p.id}>
                        {p.name} <span class="muted small">deleted <Time ms={p.deleted_at} />{p.remove_at ? `, removed for good on ${absTime(p.remove_at)}` : ""}</span>
                      </div>
                    ))}
                  <div class="muted small">Kept for 30 days, then removed for good. Until then the account's own people bring one back with Undo delete on their overview, or remove it at once with Delete now there.</div>
                </dd>
              </>
            )}
            <dt>Keys</dt>
            <dd>
              {a.keys.length === 0 ? (
                <span class="muted">none yet</span>
              ) : (
                a.keys.map((k) => (
                  <span key={k.key_id}>
                    <KeyId id={k.key_id} /> {a.primary_key_id === k.key_id && <Pill level="info">Primary</Pill>}{" "}
                    {k.verifier_source && (
                    <button class="btn sm ghost" data-testid="reset-verifier" title="Clear this key's check value and pending proposals; its devices propose it again" onClick={() => setResetKey(k.key_id)}>
                      Reset check value
                    </button>
                    )}{" "}
                  </span>
                ))
              )}
            </dd>
          </dl>
        </div>
      </section>

      {resetKey && (
        <ConfirmDialog
          title="Reset this key's check value?"
          confirmLabel="Reset"
          onClose={() => setResetKey(null)}
          onConfirm={async () => {
            await adm().resetVerifier(a.id, resetKey);
            setResetKey(null);
            toast("Check value reset. The devices that hold the key propose it again.");
            q.reload();
          }}
        >
          Recovery-key installs of this key wait until two devices that hold it agree on a new value, or the account owner accepts one.
        </ConfirmDialog>
      )}

      {dlg === "disable" && (
        <ConfirmDialog
          title={`Disable "${a.name}"?`}
          confirmLabel="Disable account"
          danger
          onClose={() => setDlg(null)}
          onConfirm={async () => {
            await adm().setDisabled(a.id, true);
            toast(`${a.name} disabled.`);
            q.reload();
          }}
        >
          <p class="small">Its devices get an error on every request and pause syncing; its people see a notice instead of their profiles. Nothing is deleted, and enabling the account undoes this.</p>
        </ConfirmDialog>
      )}
      {detach && (
        <ConfirmDialog
          title={`Detach ${detach}?`}
          confirmLabel="Detach email"
          danger
          onClose={() => setDetach(null)}
          onConfirm={async () => {
            await adm().detachEmail(a.id, detach);
            toast(`${detach} detached.`);
            q.reload();
          }}
        >
          <p class="small">That email can no longer sign in to {a.name}. It would have to ask for access again. The last email of an account cannot be detached.</p>
        </ConfirmDialog>
      )}
      {revoke && (
        <ConfirmDialog
          title={`Revoke "${revoke.name}"?`}
          confirmLabel="Revoke device"
          danger
          onClose={() => setRevoke(null)}
          onConfirm={async () => {
            await adm().revokeDevice(revoke.id);
            toast(`${revoke.name} was revoked.`);
            q.reload();
          }}
        >
          <p class="small">Its tokens stop working immediately. Files on that computer stay. To use it again, {OPEN_APP} on it, press Connect this computer again and approve it.</p>
        </ConfirmDialog>
      )}
      {dlg === "merge" && <MergeDialog target={a} onClose={() => setDlg(null)} onDone={() => q.reload()} />}
    </>
  );
}

function MergeDialog({ target, onClose, onDone }: { target: AdminAccount; onClose: () => void; onDone: () => void }) {
  const list = useAsync(() => adm().accounts(), []);
  const [sid, setSid] = useState("");
  const [typed, setTyped] = useState("");
  const a = useAction();
  const others = (list.data ?? []).filter((x) => x.id !== target.id);
  const src = others.find((x) => x.id === sid) ?? null;
  const ok = !!src && typed.trim() === src.name;
  const run = async () => {
    if (!src) return;
    const done = await a.run(async () => {
      await adm().merge(target.id, src.id);
      return true;
    });
    if (done) {
      toast(`"${src.name}" was merged into "${target.name}".`);
      onDone();
      onClose();
    }
  };
  return (
    <Dialog
      title={`Merge into "${target.name}"`}
      label="Merge accounts"
      onClose={() => !a.busy && onClose()}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            Cancel
          </button>
          <button class="btn danger solid" disabled={!ok || a.busy} onClick={run}>
            {a.busy && <Spinner />} Merge accounts
          </button>
        </>
      }
    >
      <div class="stack">
        <label class="field">
          Account to merge from (it is removed)
          <select class="input" value={sid} onChange={(e) => (setSid((e.target as HTMLSelectElement).value), setTyped(""))}>
            <option value="">Choose an account…</option>
            {others.map((x) => (
              <option key={x.id} value={x.id}>
                {x.name} ({x.identities.join(", ") || "no emails"})
              </option>
            ))}
          </select>
        </label>
        {list.loading && <Loading what="Loading accounts…" />}
        {list.error && <ErrorBox error={list.error} retry={list.reload} />}
        {src && (
          <>
            <Banner level="warn" title={`"${src.name}" will be merged INTO "${target.name}"`}>
              All {plural(src.identities.length, "email")}, {plural(src.device_count, "device")} and {plural(src.profile_count, "profile")} of <strong>{src.name}</strong> move to <strong>{target.name}</strong>, together with its encryption keys. <strong>{src.name}</strong> is then deleted. This cannot be undone.
            </Banner>
            <ul class="small">
              <li>
                The two accounts use different encryption keys. Afterwards the devices of <strong>{target.name}</strong> lack the keys of <strong>{src.name}</strong>, and the other way round, so every device will need keys shared before it can read all profiles. Do that from Devices, Share key, on a computer that has them.
              </li>
              <li>Until then a device skips profiles it cannot decrypt. Nothing is lost.</li>
              <li>A profile whose name already exists in {target.name} gets the suffix " (merged)". {target.name}'s primary key stays primary.</li>
            </ul>
            <label class="field">
              Type <code>{src.name}</code> to confirm
              <input class="input" value={typed} autocomplete="off" spellcheck={false} onInput={(e) => setTyped((e.target as HTMLInputElement).value)} />
            </label>
          </>
        )}
        {a.error && <ErrorBox error={a.error} what="The merge did not happen" />}
      </div>
    </Dialog>
  );
}

// ---------------------------------------------------------------- sign-ups
type SFilter = "pending" | "approved" | "denied" | "all";
function Signups() {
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
                <th>Email</th>
                <th>Asked</th>
                <th>Status</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {q.data.map((s) => (
                <tr key={s.email}>
                  <td data-label="Email" class="wrapany">
                    <strong>{s.email}</strong>
                  </td>
                  <td data-label="Asked">
                    <Time ms={s.created_at} />
                  </td>
                  <td data-label="Status">
                    <Pill level={s.status === "pending" ? "warn" : s.status === "approved" ? "ok" : "bad"}>{s.status}</Pill>
                    {s.decided_by && (
                      <div class="muted small">
                        by {s.decided_by} <Time ms={s.decided_at} />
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

// ---------------------------------------------------------------- admins
function Admins() {
  const q = useAsync(() => adm().admins(), []);
  const [email, setEmail] = useState("");
  const [removing, setRemoving] = useState<AdminEntry | null>(null);
  const a = useAction();
  const add = async () => {
    const ok = await a.run(async () => {
      await adm().addAdmin(email.trim());
      return true;
    });
    if (ok) {
      toast(`${email.trim()} is now an admin.`);
      setEmail("");
      q.reload();
    }
  };
  return (
    <>
      <PageHead title="Admins" sub="Admins see account metadata and can manage accounts. They never see profile contents.">
        <button class="btn" onClick={q.reload} disabled={q.loading}>
          Refresh
        </button>
      </PageHead>
      {q.error && <ErrorBox error={q.error} retry={q.reload} />}
      {q.loading && !q.data && <Loading what="Loading admins…" />}
      {q.data && (
        <div class="card scroll-x">
          <table class="t stackable" aria-label="Admins">
            <thead>
              <tr>
                <th>Email</th>
                <th>Added</th>
                <th>Kind</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {q.data.map((x) => (
                <tr key={x.email}>
                  <td data-label="Email" class="wrapany">
                    <strong>{x.email}</strong>
                  </td>
                  <td data-label="Added">
                    {x.added_at ? (
                      <>
                        <Time ms={x.added_at} /> {x.added_by && <span class="muted small">by {x.added_by}</span>}
                      </>
                    ) : (
                      <span class="muted">server configuration</span>
                    )}
                  </td>
                  <td data-label="Kind">
                    {x.bootstrap ? (
                      <Pill level="info" title="Set in the server configuration; always an admin; cannot be removed here">
                        Bootstrap
                      </Pill>
                    ) : (
                      <Pill level="neutral">Added here</Pill>
                    )}
                  </td>
                  <td>
                    {x.removable ? (
                      <button class="btn sm danger" onClick={() => setRemoving(x)}>
                        Remove…
                      </button>
                    ) : (
                      <span class="muted small">cannot be removed</span>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <section class="block" aria-label="Add an admin">
        <header>
          <h2>Add an admin</h2>
        </header>
        <div class="card pad">
          <div class="row">
            <label class="sr" for="admin-email">
              Admin email
            </label>
            <input id="admin-email" class="input" type="email" placeholder="name@example.org" value={email} style="max-width:320px" onInput={(e) => setEmail((e.target as HTMLInputElement).value)} onKeyDown={(e) => e.key === "Enter" && email.trim() && add()} />
            <button class="btn primary" disabled={!email.trim() || a.busy} onClick={add}>
              Add admin
            </button>
          </div>
          <p class="muted small" style="margin-top:8px">
            The person must still sign in through Cloudflare Access with that email. Being an admin gives no access to anyone's profile data.
          </p>
          {a.error && <ErrorBox error={a.error} what="Could not add the admin" />}
        </div>
      </section>
      {removing && (
        <ConfirmDialog
          title={`Remove ${removing.email} as admin?`}
          confirmLabel="Remove admin"
          danger
          onClose={() => setRemoving(null)}
          onConfirm={async () => {
            await adm().removeAdmin(removing.email);
            toast(`${removing.email} is no longer an admin.`);
            q.reload();
          }}
        >
          <p class="small">They keep their own account but lose the admin section. The last admin cannot be removed unless a server-configured admin exists.</p>
        </ConfirmDialog>
      )}
    </>
  );
}

// ---------------------------------------------------------------- pending codes
function Codes() {
  const q = useAsync(() => adm().enrollments(), []);
  return (
    <>
      <PageHead title="Pending codes" sub="Every device waiting for approval on the server, whichever account it will join.">
        <button class="btn" onClick={q.reload} disabled={q.loading}>
          Refresh
        </button>
      </PageHead>
      {q.error && <ErrorBox error={q.error} retry={q.reload} />}
      {q.loading && !q.data && <Loading what="Loading…" />}
      {q.data && q.data.length === 0 && (
        <Empty title="Nobody is waiting">
          <p>Codes appear when someone sets up foxsync on a new computer. They expire after {ENROLL_CODE_MINUTES} minutes.</p>
        </Empty>
      )}
      {q.data && q.data.length > 0 && (
        <div class="card scroll-x">
          <table class="t stackable" aria-label="Pending codes">
            <thead>
              <tr>
                <th>Code</th>
                <th>Device</th>
                <th>Key fingerprint</th>
                <th>Asked</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {q.data.map((e: Enrollment) => (
                <tr key={e.user_code}>
                  <td data-label="Code">
                    <code>{e.user_code}</code>
                  </td>
                  <td data-label="Device">{e.name}</td>
                  <td data-label="Key fingerprint">
                    <code>{fingerprint(e.pubkey)}</code>
                  </td>
                  <td data-label="Asked">
                    <Time ms={e.created_at} />
                  </td>
                  <td>
                    <a class="btn sm" href={`#/enroll?code=${encodeURIComponent(e.user_code)}`}>
                      Review…
                    </a>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <p class="muted small" style="margin-top:12px">
        To revoke a device that is already enrolled, open its account under <a href="#/admin/accounts">Accounts</a> and choose Revoke.
      </p>
    </>
  );
}

// ---------------------------------------------------------------- audit
function Audit() {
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
                <th>Who</th>
                <th>What</th>
                <th>Target</th>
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
                  <td data-label="Who" class="wrapany">
                    {e.actor_email ?? "-"}
                  </td>
                  <td data-label="What">
                    <code>{e.action}</code>
                    {e.detail != null && <div class="muted small wrapany">{JSON.stringify(e.detail)}</div>}
                  </td>
                  <td data-label="Target" class="wrapany">
                    <span class="small">{e.target ?? "-"}</span>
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
