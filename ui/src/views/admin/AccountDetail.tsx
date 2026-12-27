import { useState } from "preact/hooks";
import { absTime, plural, OPEN_APP } from "../../format";
import { quotaBytes } from "../../errors";
import { Email } from "../../email";
import { remote, toast, useAsync } from "../../store";
import type { AdminAccount } from "../../adminapi/accounts";
import type { UpdateChannel } from "../../types";
import { Banner, ConfirmDialog, Crumbs, ErrorBox, Loading, PageHead, Pill, Time, useAction } from "../../ui";
import { KeyId } from "../Account";
import { AccountState } from "./Accounts";
import { MergeDialog } from "./Merge";
import { DeleteAccount } from "./Deletion";
import { when } from "./backup/words";
import { Refusal, refusalOf, type Refused } from "./refusal";
import type { Confirm } from "../../adminapi/backup";

const adm = () => remote().admin;

const GIB = 1024 ** 3;

/** Per-account storage limit: shows use against the limit, sets an override in GB, or goes back to the default. */
function QuotaEditor({ a, onSaved }: { a: AdminAccount; onSaved: () => void }) {
  const def = a.quota_default_bytes ?? 20 * GIB;
  const cur = a.quota_bytes ?? null;
  const [gb, setGb] = useState(cur === null ? "" : String(+(cur / GIB).toFixed(2)));
  const act = useAction();
  const n = gb.trim() === "" ? null : Number(gb);
  const valid = n === null || (Number.isFinite(n) && n >= 0 && n <= 1024 * 1024);
  const [refused, setRefused] = useState<({ bytes: number | null } & Refused) | null>(null);
  const [waits, setWaits] = useState<number | null>(null);
  const save = async (bytes: number | null, confirm: Confirm = { accept_deletions: false }) => {
    const ok = await act.run(async () => {
      try {
        setWaits((await adm().setQuota(a.id, bytes, confirm)).hold_until);
      } catch (e) {
        const r = refusalOf(e, refused);
        if (!r) throw e;
        setRefused({ bytes, ...r });
        return false;
      }
      return true;
    });
    if (ok) {
      setRefused(null);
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
          <input id="quota-gb" class="input" type="number" min="0" step="any" placeholder={String(+(def / GIB).toFixed(2))} value={gb} style="max-width:160px" onInput={(e) => (setGb((e.target as HTMLInputElement).value), setRefused(null))} />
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
        {refused && <Refusal refused={refused} label="Hold to save the limit" onConfirm={(c) => void save(refused.bytes, c)} onBack={() => setRefused(null)} />}
        {waits !== null && (
          <p class="impact" role="status">
            Old versions over the new limit are deleted from {when(waits)} at the earliest. Until then you can <a href="#/admin/backup/default">cancel the change</a>.
          </p>
        )}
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

/** What the detached address means for the Cloudflare login list. */
const DETACHED = {
  leaving: "It is taken off the Cloudflare login list.",
  needed: "It stays on the Cloudflare login list: an administrator or an open invitation needs it.",
  by_hand: "foxsync did not add it to the Cloudflare login list, so an entry made by hand stays there.",
  no_list: "If you added it to the Cloudflare login list yourself, remove it there too.",
};

export function AccountDetail({ id }: { id: string }) {
  const q = useAsync(() => adm().account(id), [id]);
  const [dlg, setDlg] = useState<null | "merge" | "disable">(null);
  const [revoke, setRevoke] = useState<AdminAccount["devices"][number] | null>(null);
  const [detach, setDetach] = useState<string | null>(null);
  // the address detached last, when it is an administrator all the same
  const [stillAdmin, setStillAdmin] = useState<{ account: string; email: string } | null>(null);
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
        <AccountState a={a} />
        <a class="btn" data-testid="account-computers" href={`#/admin/devices?account=${a.id}`}>
          Computers ({a.devices.length})
        </a>
        <a class="btn" href={`#/admin/audit?account=${a.id}&range=all`}>
          Activity
        </a>
        {a.deleting_at ? null : disabled ? (
          <button class="btn" onClick={toggle} disabled={act.busy}>
            Enable account
          </button>
        ) : (
          <button class="btn danger" onClick={() => setDlg("disable")}>
            Disable account…
          </button>
        )}
        {!a.deleting_at && (
          <button class="btn" onClick={() => setDlg("merge")}>
            Merge another account into this one…
          </button>
        )}
      </PageHead>
      {act.error && <ErrorBox error={act.error} what="That did not work" />}
      {a.deleting_at && (
        <Banner level="warn" title="This account is being deleted">
          Nothing can be added to it. It disappears from the list when the deletion is done.
        </Banner>
      )}
      {a.backup_group && (
        <p class="small muted">
          Backup group: <strong>{a.backup_group.name}</strong>
        </p>
      )}

      <section class="block" aria-label="Email addresses">
        <header>
          <h2>Email addresses</h2>
          <span class="sub">Each one signs in to this account</span>
        </header>
        {stillAdmin?.account === a.id && (
          <div data-testid="still-admin">
            <Banner level="warn" title={`${stillAdmin.email} is still an administrator`}>
              Administrator rights go by address, so removing it took none away. Remove them under <a href="#/admin/admins">Admins</a>; an administrator set in the server's configuration is taken out of BOOTSTRAP_ADMINS there.
            </Banner>
          </div>
        )}
        <div class="card pad">
          <ul class="plain">
            {a.identities.map((i) => (
              <li key={i.email} class="row" style="padding:4px 0">
                <Email value={i.email} />
                <span class="muted small">last login <Time ms={i.last_login_at} /></span>
                <span class="right">
                  <button class="btn sm danger" onClick={() => setDetach(i.email)}>
                    Remove…
                  </button>
                </span>
              </li>
            ))}
          </ul>
          <div class="row" style="margin-top:var(--s3)">
            <label class="sr" for="attach-email">
              Email address to add
            </label>
            <input id="attach-email" class="input" type="email" placeholder="name@example.org" value={email} style="max-width:320px" onInput={(e) => setEmail((e.target as HTMLInputElement).value)} onKeyDown={(e) => e.key === "Enter" && email.trim() && attach()} />
            <button class="btn primary" disabled={!email.trim() || act.busy} onClick={attach}>
              Add address
            </button>
          </div>
        </div>
      </section>

      <QuotaEditor a={a} onSaved={q.reload} />
      <ChannelEditor a={a} onSaved={q.reload} />

      <section class="block" aria-label="Computers">
        <header>
          <h2>Computers</h2>
          <span class="sub">{plural(liveDevs.length, "computer")}</span>
        </header>
        {a.devices.length === 0 ? (
          <p class="muted">No computers.</p>
        ) : (
          <div class="card scroll-x">
            <table class="t stackable">
              <thead>
                <tr>
                  <th>Computer</th>
                  <th>Added</th>
                  <th>Last seen</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {a.devices.map((d) => (
                  <tr key={d.id}>
                    <td data-label="Computer">
                      <strong>{d.name}</strong> {d.revoked_at && <Pill level="neutral">Removed</Pill>}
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
                          Remove…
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
                    <button class="btn sm ghost" data-testid="reset-verifier" title="Clear this key's check value and pending proposals; its computers propose it again" onClick={() => setResetKey(k.key_id)}>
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

      <DeleteAccount accountId={a.id} />

      {resetKey && (
        <ConfirmDialog
          title="Reset this key's check value?"
          confirmLabel="Reset"
          onClose={() => setResetKey(null)}
          onConfirm={async () => {
            await adm().resetVerifier(a.id, resetKey);
            setResetKey(null);
            toast("Check value reset. The computers that hold the key propose it again.");
            q.reload();
          }}
        >
          Recovery-key installs of this key wait until two computers that hold it agree on a new value, or the account owner accepts one.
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
          <p class="small">Its computers get an error on every request and pause syncing; its people see a notice instead of their profiles. Nothing is deleted, and enabling the account undoes this.</p>
        </ConfirmDialog>
      )}
      {detach && (
        <ConfirmDialog
          title={`Remove ${detach}?`}
          confirmLabel="Remove address"
          danger
          onClose={() => setDetach(null)}
          onConfirm={async () => {
            const r = await adm().detachEmail(a.id, detach);
            setStillAdmin(r.still_admin ? { account: a.id, email: detach } : null);
            toast(`${detach} detached.${r.login_list ? " " + DETACHED[r.login_list] : ""}`);
            q.reload();
          }}
        >
          <p class="small">That email address can no longer sign in to {a.name}. It would have to ask for access again. The last email address of an account cannot be removed.</p>
        </ConfirmDialog>
      )}
      {revoke && (
        <ConfirmDialog
          title={`Remove "${revoke.name}"?`}
          confirmLabel="Remove computer"
          danger
          onClose={() => setRevoke(null)}
          onConfirm={async () => {
            await adm().revokeDevice(revoke.id);
            toast(`${revoke.name} was removed.`);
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
