import { useEffect, useState } from "preact/hooks";
import { ApiError } from "../../backend";
import { localDate, localTime } from "../../format";
import { quotaBytes } from "../../errors";
import { Email } from "../../email";
import { remote, toast, useAsync } from "../../store";
import type { AdminAccount } from "../../adminapi/accounts";
import type { UpdateChannel } from "../../types";
import { Banner, ConfirmDialog, Crumbs, Dialog, Empty, ErrorBox, FoldCard, Loading, PageHead, Pill, Spinner, Time, useAction } from "../../ui";
import { KeyId } from "../Account";
import { AccountStorageCard } from "./Storage";
import { AccountState } from "./Accounts";
import { MergeDialog } from "./Merge";
import { DeleteAccount, DeletingBox } from "./Deletion";
import { CancelChange, Review } from "./backup/shared";
import { RevokeDialog } from "./deviceParts";
import { Refusal, refusalOf, type Refused } from "./refusal";
import type { Confirm, MemberChange, PendingChange } from "../../adminapi/backup";

const adm = () => remote().admin;

const GIB = 1024 ** 3;

/** Per-account storage limit: shows use against the limit, sets a limit of its own, or goes back to the default. */
function QuotaEditor({ a, pending, onSaved }: { a: AdminAccount; pending: PendingChange[]; onSaved: () => void }) {
  const def = a.quota_default_bytes ?? 20 * GIB;
  const cur = a.quota_bytes ?? null;
  const inGb = (n: number) => String(+(n / GIB).toFixed(2));
  const own = cur === null ? "" : inGb(cur);
  const [gb, setGb] = useState(own);
  useEffect(() => setGb(own), [own]);
  const act = useAction();
  const n = Number(gb);
  const differs = gb.trim() !== "" && gb !== own;
  const valid = Number.isFinite(n) && n >= 0 && n <= 1024 * 1024;
  const [refused, setRefused] = useState<({ bytes: number | null } & Refused) | null>(null);
  const save = async (bytes: number | null, confirm: Confirm = { accept_deletions: false }) => {
    const ok = await act.run(async () => {
      try {
        await adm().setQuota(a.id, bytes, confirm);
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
      onSaved();
    }
  };
  const type = (v: string) => {
    setGb(v);
    setRefused(null);
    act.clear();
  };
  return (
    <div data-testid="quota-editor">
      <p>
        Using <strong>{quotaBytes(a.used_bytes ?? 0)}</strong> of <strong>{quotaBytes(cur ?? def)}</strong>
        {cur === null ? <span class="muted small"> (the default)</span> : <span class="muted small"> (set for this account; the default is {quotaBytes(def)})</span>}
        <span class="muted small">. Stored (encrypted) data of this account.</span>
      </p>
      {pending.map((p) => (
        <div class="impact waiting" key={p.id} data-testid="quota-waiting">
          <p>Old versions over the lower limit are deleted from {localTime(p.until)}. Until then nothing extra is deleted.</p>
          <CancelChange p={p} label="Cancel the change" onDone={onSaved} />
        </div>
      ))}
      <form
        class="row quota-form"
        onSubmit={(e) => {
          e.preventDefault();
          if (differs && valid && !act.busy) void save(Math.round(n * GIB));
        }}
      >
        <label class="sr" for="quota-gb">
          Storage limit in GB
        </label>
        <input id="quota-gb" class="input" type="number" min="0" step="any" placeholder={inGb(def)} value={gb} onInput={(e) => type((e.target as HTMLInputElement).value)} />
        <span class="muted">GB</span>
        <button type="submit" class="btn primary" disabled={!differs || !valid || act.busy}>
          Save limit
        </button>
        {cur !== null && (
          <button type="button" class="btn" disabled={act.busy} onClick={() => void save(null)}>
            Back to the default ({quotaBytes(def)})
          </button>
        )}
      </form>
      {refused && <Refusal refused={refused} label="Hold to save the limit" onConfirm={(c) => void save(refused.bytes, c)} onBack={() => setRefused(null)} />}
      {act.error && <ErrorBox error={act.error} what="Could not save the limit" />}
    </div>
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
    <div data-testid="channel-editor">
      <h3>Update channel</h3>
      <p class="muted small">For testing a build on one account.</p>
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
  );
}

/** A person's name, put right by an administrator. */
function RenameDialog({ a, onClose, onSaved }: { a: AdminAccount; onClose: () => void; onSaved: () => void }) {
  const [name, setName] = useState(a.name);
  const act = useAction();
  const can = name.trim() !== "" && name.trim() !== a.name && !act.busy;
  const save = async () => {
    const ok = await act.run(async () => {
      await adm().rename(a.id, name.trim());
      return true;
    });
    if (ok) {
      toast(`The name is now ${name.trim()}.`);
      onSaved();
      onClose();
    }
  };
  return (
    <Dialog
      title="Change name"
      onClose={() => !act.busy && onClose()}
      footer={
        <>
          <button type="button" class="btn" onClick={onClose} disabled={act.busy}>
            Cancel
          </button>
          <button type="submit" form="rename-account" class="btn primary" disabled={!can}>
            {act.busy && <Spinner />} Save name
          </button>
        </>
      }
    >
      <form
        id="rename-account"
        onSubmit={(e) => {
          e.preventDefault();
          if (can) void save();
        }}
      >
        <label class="field">
          Name
          <input class="input" value={name} maxLength={64} autocomplete="off" onInput={(e) => setName((e.target as HTMLInputElement).value)} />
        </label>
        {act.error && <ErrorBox error={act.error} what="Could not change the name" />}
      </form>
    </Dialog>
  );
}

/** Which backup group the whole account is in, chosen here as on the group's own page. */
function GroupDialog({ a, onClose, onSaved }: { a: AdminAccount; onClose: () => void; onSaved: () => void }) {
  const groups = useAsync(() => adm().groups({ limit: 200 }), []);
  const current = a.backup_group?.id ?? "";
  const [pick, setPick] = useState(current);
  const rows = groups.data?.rows ?? [];
  const chosen = rows.find((g) => g.id === pick);
  const change: MemberChange = pick ? { add_accounts: [a.id] } : { remove_accounts: [a.id] };
  const target = pick || current;
  return (
    <Dialog title={`Backup group of ${a.name}`} onClose={onClose} footer={<button class="btn" onClick={onClose}>Close</button>}>
      {groups.error && <ErrorBox error={groups.error} retry={groups.reload} what="Could not load the groups" />}
      {!groups.data && !groups.error && <Spinner label="Loading" />}
      {groups.data && (
        <label class="field">
          Group
          <select class="input" value={pick} onChange={(e) => setPick((e.target as HTMLSelectElement).value)}>
            <option value="">None: the default settings</option>
            {rows.map((g) => (
              <option key={g.id} value={g.id}>
                {g.name}
              </option>
            ))}
          </select>
        </label>
      )}
      {groups.data && rows.length === 0 && (
        <p class="small">
          There are no groups yet. <a href="#/admin/backup/groups?g=new">Make one</a>.
        </p>
      )}
      {pick !== current && (
        <Review
          label="Change the group"
          keeps={chosen?.rules}
          change={{ kind: "members", id: target, ...change }}
          onSave={async (confirm) => {
            await adm().changeMembers(target, change, confirm);
            toast("Backup group saved.");
            onSaved();
            onClose();
          }}
        />
      )}
    </Dialog>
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
  const [dlg, setDlg] = useState<null | "merge" | "disable" | "rename" | "group">(null);
  const [revoke, setRevoke] = useState<AdminAccount["devices"][number] | null>(null);
  const [detach, setDetach] = useState<string | null>(null);
  // the address detached last, when it is an administrator all the same
  const [stillAdmin, setStillAdmin] = useState<{ account: string; email: string } | null>(null);
  const [resetKey, setResetKey] = useState<string | null>(null);
  const [email, setEmail] = useState("");
  const act = useAction();
  const waits = useAsync(() => adm().pendingChanges(), [id, q.data]);
  const crumbs = (last: string) => [{ label: "Admin", href: "#/admin" }, { label: "Accounts", href: "#/admin/accounts" }, { label: last }];
  if (q.error && !q.data) {
    if (q.error instanceof ApiError && q.error.code === "account_not_found")
      return (
        <>
          <PageHead title="Account" crumbs={crumbs("Account")} />
          <Empty title="This account no longer exists.">
            <p>
              <a class="btn" href="#/admin/accounts">
                Back to accounts
              </a>
            </p>
          </Empty>
        </>
      );
    return (
      <>
        <Crumbs items={crumbs("Account")} />
        <ErrorBox error={q.error} retry={q.reload} />
      </>
    );
  }
  if (!q.data) return <Loading what="Loading the account…" />;
  const a = q.data;
  const disabled = a.disabled_at !== null;
  const attach = async () => {
    let listed = false;
    const ok = await act.run(async () => {
      listed = (await adm().attachEmail(a.id, email.trim())).login_list === "adding";
      return true;
    });
    if (ok) {
      toast(`${email.trim()} attached.` + (listed ? " It is added to the Cloudflare login list." : ""));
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
  const profiles = a.profiles.filter((p) => !p.deleted_at);
  const gone = a.profiles.filter((p) => p.deleted_at);
  const seen = Math.max(0, ...liveDevs.map((d) => d.last_seen_at ?? 0));
  const quotaWaits = (waits.data ?? []).filter((p) => p.action === "account.quota" && p.account_id === a.id && p.can_cancel);
  const head = (
    <PageHead title={a.name} crumbs={crumbs(a.name)} sub={<>Created {localDate(a.created_at)}</>}>
      <AccountState a={a} />
      {!a.deleting_at && (
        <button type="button" class="btn" onClick={() => setDlg("rename")}>
          Change name…
        </button>
      )}
      <a class="btn" href={`#/admin/audit?account=${a.id}&range=all`}>
        What happened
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
    </PageHead>
  );
  // nothing can be changed any more: only how far it is
  if (a.deleting_at)
    return (
      <>
        {head}
        <DeletingBox accountId={a.id} />
      </>
    );
  return (
    <>
      {head}
      {act.error && <ErrorBox error={act.error} what="That did not work" />}
      {stillAdmin?.account === a.id && (
        <div data-testid="still-admin">
          <Banner level="warn" title={`${stillAdmin.email} is still an administrator`}>
            Administrator rights go by address, so removing it took none away. Remove them under <a href="#/admin/admins">Admins</a>; an administrator set in the server's configuration is taken out of BOOTSTRAP_ADMINS there.
          </Banner>
        </div>
      )}
      <AccountStorageCard key={a.id + ":" + (a.used_bytes ?? 0) + ":" + (a.quota_bytes ?? "")} id={a.id} />
      <div class="folds">
        <FoldCard id="emails" title={`Email addresses (${a.identities.length})`} fact={a.identities[0] ? <Email value={a.identities[0].email} /> : "none"}>
          <p class="muted small">Each one signs in to this account.</p>
          <ul class="plain">
            {a.identities.map((i) => (
              <li key={i.email} class="row" style="padding:4px 0">
                <Email value={i.email} />
                <span class="muted small">
                  last login <Time ms={i.last_login_at} />
                </span>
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
        </FoldCard>

        <FoldCard
          id="storage"
          title="Storage limit"
          fact={
            <>
              {quotaBytes(a.used_bytes ?? 0)} of {quotaBytes(a.quota_bytes ?? a.quota_default_bytes ?? 20 * GIB)}
              {quotaWaits.length > 0 && " · a lower limit can still be cancelled"}
            </>
          }
        >
          <QuotaEditor a={a} pending={quotaWaits} onSaved={q.reload} />
        </FoldCard>

        <FoldCard id="computers" title={`Computers (${liveDevs.length})`} fact={seen ? <>last seen <Time ms={seen} /></> : "none connected"}>
          {a.devices.length === 0 ? (
            <p class="muted">No computers.</p>
          ) : (
            <div class="scroll-x">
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
          {a.devices.length > 0 && (
            <p>
              <a data-testid="account-computers" href={`#/admin/devices?account=${a.id}`}>
                Show under Computers
              </a>
            </p>
          )}
        </FoldCard>

        <FoldCard id="profiles" title={`Profiles (${profiles.length})`} fact={profiles.length ? profiles.slice(0, 3).map((p) => p.name).join(", ") + (profiles.length > 3 ? ", …" : "") : "none"}>
          <p class="muted small">Names only: nobody can see what is in a profile.</p>
          <ul class="plain">
            {profiles.map((p) => (
              <li key={p.id}>
                <a href={`#/admin/accounts/${a.id}/${p.id}`}>{p.name}</a>
              </li>
            ))}
          </ul>
          {gone.length > 0 && (
            <div data-testid="admin-deleted">
              <h3>Deleted profiles</h3>
              {gone.map((p) => (
                <div key={p.id}>
                  {p.name}{" "}
                  <span class="muted small">
                    deleted <Time ms={p.deleted_at} />
                    {p.remove_at ? `, removed for good ${localTime(p.remove_at)}` : ""}
                  </span>
                </div>
              ))}
              <div class="muted small">Kept for 30 days, then removed for good. Until then the account's own people bring one back with Undo delete on their overview, or remove it at once with Delete now there.</div>
            </div>
          )}
        </FoldCard>

        <FoldCard id="group" title="Backup group" fact={a.backup_group?.name ?? "none"}>
          <p>{a.backup_group ? <>This account is in the group <a href={"#/admin/backup/groups?g=" + a.backup_group.id}>{a.backup_group.name}</a>.</> : "This account is in no group: it follows its own settings, else the default settings."}</p>
          <button type="button" class="btn" onClick={() => setDlg("group")}>
            Change…
          </button>
        </FoldCard>

        <FoldCard id="more" title="More" fact="updates, keys, merge, id">
          <ChannelEditor a={a} onSaved={q.reload} />
          <h3>Keys</h3>
          {a.keys.length === 0 ? (
            <p class="muted">none yet</p>
          ) : (
            <ul class="plain">
              {a.keys.map((k) => (
                <li key={k.key_id}>
                  <KeyId id={k.key_id} /> {a.primary_key_id === k.key_id && <Pill level="info">Primary</Pill>}{" "}
                  <span class="muted small">{profiles.filter((p) => p.key_id === k.key_id).map((p) => p.name).join(", ")}</span>{" "}
                  {k.verifier_source && (
                    <button class="btn sm ghost" data-testid="reset-verifier" title="Clear this key's check value and pending proposals; its computers propose it again" onClick={() => setResetKey(k.key_id)}>
                      Reset check value
                    </button>
                  )}
                </li>
              ))}
            </ul>
          )}
          <h3>Merge</h3>
          <button type="button" class="btn" onClick={() => setDlg("merge")}>
            Merge another account into this one…
          </button>
          <h3>Id</h3>
          <p class="wrapany">
            <code>{a.id}</code>
          </p>
        </FoldCard>

        <FoldCard id="delete" title="Delete account">
          <DeleteAccount accountId={a.id} />
        </FoldCard>
      </div>

      {dlg === "rename" && <RenameDialog a={a} onClose={() => setDlg(null)} onSaved={q.reload} />}
      {dlg === "group" && <GroupDialog a={a} onClose={() => setDlg(null)} onSaved={q.reload} />}
      {resetKey && (
        <ConfirmDialog
          title="Reset this key's check value?"
          confirmLabel="Reset"
          hold="Hold to reset"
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
          hold="Hold to disable"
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
          hold="Hold to remove the address"
          danger
          onClose={() => setDetach(null)}
          onConfirm={async () => {
            const r = await adm().detachEmail(a.id, detach);
            setStillAdmin(r.still_admin ? { account: a.id, email: detach } : null);
            toast(`${detach} removed.${r.login_list ? " " + DETACHED[r.login_list] : ""}`);
            q.reload();
          }}
        >
          <p class="small">That email address can no longer sign in to {a.name}. It would have to ask for access again. The last email address of an account cannot be removed.</p>
        </ConfirmDialog>
      )}
      {revoke && (
        // the same dialog as under Computers, with the same words
        <RevokeDialog d={{ ...revoke, account: { id: a.id, name: a.name, emails: a.identities.map((x) => x.email) }, agent_version: revoke.agent_version ?? null, blocked: false, hardware: "none", own_account: a.own_account }} onClose={() => setRevoke(null)} onDone={q.reload} />
      )}
      {dlg === "merge" && <MergeDialog target={a} onClose={() => setDlg(null)} onDone={() => q.reload()} />}
    </>
  );
}
