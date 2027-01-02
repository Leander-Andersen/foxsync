import { useState } from "preact/hooks";
import { awaitingCode, missingKeys } from "../derive";
import { quotaBytes } from "../errors";
import { bytes, plural, shortId } from "../format";
import { isLocal, local, refresh, remote, session, setSession, toast, useAsync, useOverview } from "../store";
import type { DeviceInfo, Overview, PendingVerifier, Usage } from "../types";
import { NewKey } from "./NewKey";
import { MyReports } from "./MyReports";
import { EnterKeyHint, EnterRecoveryKey, ShowRecoveryKey } from "./RecoveryKey";
import { Banner, ConfirmDialog, Dialog, ErrorBox, HoldButton, Loading, PageHead, Pill, PrivacyLine, Spinner, useAction } from "../ui";

export const KeyId = ({ id }: { id: string }) => (
  <code title={id} class="keyid">
    {shortId(id)}
  </code>
);

/** Local mode: syncing is paused because the account hit a usage limit (the daemon's note, plain wording). */
export function QuotaBanner() {
  const st = useAsync(() => local().status(), []);
  const q = st.data?.quota;
  if (!q) return null;
  return (
    <div style="margin-bottom:12px" data-testid="quota-banner">
      {q.quota === "agent_too_old" ? (
        <Banner level="warn" title="Update needed">
          {q.message} foxsync is checking for an update; you can also install it under <a href="#/settings">Settings</a>.
        </Banner>
      ) : (
        <Banner level="warn" title="Syncing is paused by a usage limit">
          {q.message} foxsync tries again by itself.
        </Banner>
      )}
    </div>
  );
}

/** Storage and daily syncs against the account's limits. */
export function UsageCard({ usage }: { usage?: Usage }) {
  if (!usage) return null;
  const pct = usage.storage_bytes_limit > 0 ? Math.min(100, (usage.storage_bytes_used / usage.storage_bytes_limit) * 100) : 0;
  const tone = pct >= 95 ? "bad" : pct >= 80 ? "warn" : "ok";
  return (
    <section class="block" aria-label="Usage" data-testid="usage">
      <header>
        <h2>Usage</h2>
        <span class="sub">What this account has stored, against its limits</span>
      </header>
      <div class="card pad">
        <dl class="kv">
          <dt>Storage</dt>
          <dd>
            <span data-testid="usage-storage">
              {quotaBytes(usage.storage_bytes_used)} of {quotaBytes(usage.storage_bytes_limit)}
            </span>
            {usage.storage_bytes_overridden && <span class="muted small"> (limit set by an administrator)</span>}
            <div class={"meter " + tone} role="meter" aria-label="Storage used" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(pct)} aria-valuetext={`${Math.round(pct)} percent of the storage limit used`} data-testid="usage-meter">
              <span style={`width:${pct}%`} />
            </div>
            <div class="muted small">{pct < 1 && usage.storage_bytes_used > 0 ? "Less than 1" : Math.round(pct)}% used</div>
            <FullBy usage={usage} />
          </dd>
          {usage.commits_today >= usage.commits_per_day_limit * 0.8 && (
            <>
              <dt>Syncs today</dt>
              <dd data-testid="usage-commits">
                {usage.commits_today} of {usage.commits_per_day_limit} <span class="muted small">(counted again from midnight UTC)</span>
              </dd>
            </>
          )}
        </dl>
      </div>
    </section>
  );
}

/** "Full by 2027-03-01 at +120 MiB a day": this account's own trend, from the daily usage history. Silent on servers that do not send it. */
function FullBy({ usage }: { usage: Usage }) {
  if (usage.growth_bytes_per_day === undefined) return null;
  const pace = usage.growth_bytes_per_day;
  const full = usage.storage_bytes_used >= usage.storage_bytes_limit && usage.storage_bytes_limit > 0;
  let text: string;
  if (full) text = "The storage limit is reached: new uploads are refused until older versions are pruned or the limit is raised.";
  else if (pace <= 0) text = "Storage is not growing at the moment, so it will not fill up at this pace.";
  else if (usage.full_by) text = `At the current pace (+${bytes(pace)} a day, last 14 days) the storage is full by ${usage.full_by}.`;
  else text = `Growing by about ${bytes(pace)} a day, which is more than five years from full.`;
  return (
    <div class={"small " + (full ? "" : "muted")} data-testid="usage-fullby" title="Projection from this account's usage over the last 14 days. The oldest versions are pruned by the retention rules first.">
      {text}
    </div>
  );
}

export function Account() {
  const { data: ov } = useOverview();
  const [renaming, setRenaming] = useState(false);
  const keys = useAsync(async () => (isLocal() ? local().keys() : null), []);
  // what this computer holds itself: known without the server (DESIGN section 92)
  const st = useAsync(async () => (isLocal() ? local().status() : null), []);
  if (!ov) return <AccountWithoutServer />;
  const acc = ov.account;
  const s = session();
  const live = ov.devices.filter((d) => !d.revoked_at);
  const name = acc?.name ?? s?.account?.name ?? "Account";
  return (
    <>
      <PageHead title="Account" sub="Your account, how much it stores, and your recovery key.">
        {!isLocal() && (
          <button class="btn" onClick={() => setRenaming(true)}>
            Rename
          </button>
        )}
      </PageHead>
      {isLocal() && <QuotaBanner />}
      <section class="block" aria-label="Recovery key">
        <header>
          <h2>Recovery key</h2>
          <span class="sub">The only way back to your profiles if every computer is lost.</span>
        </header>
        {!isLocal() && <p data-testid="where-recovery">To see your recovery key, open foxsync on a computer and go to Account.</p>}
        {!!keys.data?.codes?.length && live.some((d) => awaitingCode(d).length > 0) && (
          <p data-testid="account-check-code">
            Check code:{" "}
            {keys.data.codes
              .filter((c) => live.some((d) => awaitingCode(d).includes(c.key_id)))
              .map((c) => (
                <code class="checkcode" key={c.key_id}>
                  {c.code}{" "}
                </code>
              ))}
            <span class="muted small">
              {" "}
              Type it on {live.filter((d) => awaitingCode(d).length > 0).map((d) => d.name).join(", ")}.
            </span>
          </p>
        )}
        {!!st.data?.key_ids?.length && <ShowRecoveryKey />}
        {isLocal() && (
          <EnterRecoveryKey
            onDone={() => {
              keys.reload();
              st.reload();
              void refresh();
            }}
          />
        )}
      </section>
      {isLocal() && keys.data && keys.data.needs.length > 0 && (
        <div style="margin-bottom:12px">
          <Banner level="warn" title={`${plural(keys.data.needs.length, "profile")} on this account need${keys.data.needs.length === 1 ? "s" : ""} a key this computer does not have`}>
            {keys.data.needs.map((n) => n.name).join(", ")}. Share the key from a computer that has it (Computers, Share key), or with its recovery key: <EnterKeyHint />.
          </Banner>
        </div>
      )}
      <UsageCard usage={acc?.usage} />

      <div class="card pad">
        <dl class="kv">
          <dt>Account name</dt>
          <dd>
            <strong>{name}</strong>
          </dd>
          {s && (
            <>
              <dt>Signed in as</dt>
              <dd>{s.email}</dd>
              <dt>Email addresses on this account</dt>
              <dd>
                {s.email}
                <div class="muted small">
                  Email addresses are added and removed by an administrator, not from here.{" "}
                  {s.is_admin && s.account && <a href={`#/admin/accounts/${s.account.id}`}>Open this account in the admin section</a>}
                </div>
              </dd>
            </>
          )}
          <dt>Computers</dt>
          <dd>{plural(live.length, "computer")}</dd>
          <dt>Profiles</dt>
          <dd>{plural(ov.profiles.filter((p) => !p.deleted_at).length, "profile")}</dd>
        </dl>
      </div>

      <MyReports />
      {!isLocal() && <PendingVerifiers />}
      <section class="block" aria-label="Encryption keys">
        <details class="technical" data-testid="key-details" open={!ov.account?.key_ids?.length || live.some((d) => missingKeys(ov, d).length > 0)}>
          <summary>
            <h2>Encryption keys</h2>
          </summary>
          <p class="small muted">Every profile is encrypted with one of these. The server never sees a key.</p>
          {isLocal() && keys.loading && !keys.data && <Loading what="Reading this computer's keys…" />}
          {keys.error && <ErrorBox error={keys.error} retry={keys.reload} />}
          <KeyTable ov={ov} live={live} held={keys.data?.held} />
        </details>
      </section>
      <NewKey />
      {!isLocal() && <PrivacyLine />}

      {renaming && <RenameAccount current={name} onClose={() => setRenaming(false)} />}
    </>
  );
}

/**
 * The overview could not be loaded (server away, computer revoked, account disabled): what is known here, and in the local
 * app the recovery key, which comes from this computer's own keyring.
 */
function AccountWithoutServer() {
  const { error } = useOverview();
  const st = useAsync(async () => (isLocal() ? local().status() : null), []);
  const s = session();
  return (
    <>
      <PageHead title="Account" sub={isLocal() ? "What this computer knows by itself." : "The account you are signed in to."} />
      {!error && <Loading what="Loading the account from the server…" />}
      <div class="card pad" data-testid="account-local">
        <dl class="kv">
          {s && (
            <>
              <dt>Account name</dt>
              <dd>{s.account?.name ?? "none"}</dd>
              <dt>Signed in as</dt>
              <dd>{s.email}</dd>
            </>
          )}
          {st.data && (
            <>
              <dt>This computer</dt>
              <dd>{st.data.device_name || "not set up"}</dd>
              <dt>Server</dt>
              <dd class="wrapany">
                {st.data.server ? (
                  <a href={st.data.server + "/app/"} target="_blank" rel="noopener">
                    {st.data.server}
                  </a>
                ) : (
                  "not set"
                )}
              </dd>
              <dt>Profiles synced here</dt>
              <dd>{st.data.linked}</dd>
              <dt>Keys on this computer</dt>
              <dd>
                {st.data.key_ids?.length
                  ? st.data.key_ids.map((k) => (
                      <span key={k}>
                        <KeyId id={k} />{" "}
                      </span>
                    ))
                  : "none"}
              </dd>
            </>
          )}
        </dl>
      </div>
      {!!st.data?.key_ids?.length && <ShowRecoveryKey />}
      {!isLocal() && <PrivacyLine />}
    </>
  );
}

/** Keys from before 0.5.1 whose check value no second device has confirmed yet (WS-13): the owner can accept one. */
function PendingVerifiers() {
  const q = useAsync(() => remote().pendingVerifiers(), []);
  const a = useAction();
  const [sure, setSure] = useState<PendingVerifier | null>(null);
  if (!q.data || q.data.length === 0) return null;
  const accept = async (v: PendingVerifier) => {
    await a.run(async () => {
      await remote().acceptVerifier(v.key_id, v.devices[0]!.device_id, v.hash_prefix);
      toast("Check value accepted.");
      q.reload();
    });
  };
  return (
    <section class="block" aria-label="Keys waiting for a check" data-testid="pending-verifiers">
      <header>
        <h2>Keys waiting for a check</h2>
        <span class="sub">Old keys have no check value yet. A second computer that has the key sets it by itself; if you trust one computer, accept its value here.</span>
      </header>
      {a.error && <ErrorBox error={a.error} />}
      <div class="card pad stack">
        {q.data.map((v) => (
          <div key={v.key_id + v.hash_prefix} class="stack">
            {v.disagree && (
              <Banner level="warn" title="Your computers disagree about this key">
                Different computers proposed different check values. Accept one only if you know which computer holds the right key.
              </Banner>
            )}
            {v.unregistered && (
              <Banner level="warn" title="Only you can vouch for this one">
                The server has no copy of this key for any of these computers. Accept only if you know that the computer has synced this account with this key before. A wrong value locks the real key out until an administrator resets it.
              </Banner>
            )}
            <div class="row">
              <span>
                Key <KeyId id={v.key_id} />, value <code>{v.hash_prefix}</code>, proposed by <strong>{v.devices.map((d) => d.device_name).join(", ")}</strong> ({plural(v.votes, "computer")})
                {v.unregistered && <span class="muted small"> fingerprint {v.devices.map((d) => d.fingerprint).join(", ")}</span>}
              </span>
              {v.unregistered ? (
                <HoldButton key={v.hash_prefix + String(a.busy)} label="Accept" class="sm" title="Hold for 3 seconds to accept this value" onDone={() => void accept(v)} />
              ) : (
                <button class="btn sm" disabled={a.busy} onClick={() => (v.disagree ? setSure(v) : accept(v))}>
                  {a.busy && <Spinner />} Accept
                </button>
              )}
            </div>
          </div>
        ))}
      </div>
      {sure && (
        <ConfirmDialog
          title="Accept this value although the computers disagree?"
          confirmLabel="Accept this value"
          danger
          onClose={() => setSure(null)}
          onConfirm={async () => {
            await accept(sure);
          }}
        >
          Other computers proposed a different value for this key. Accepting <code>{sure.hash_prefix}</code> decides it for the account.
        </ConfirmDialog>
      )}
    </section>
  );
}

function KeyTable({ ov, live, held }: { ov: Overview; live: DeviceInfo[]; held?: string[]; thisDevice?: undefined }) {
  const ids = ov.account?.key_ids ?? [];
  if (ids.length === 0)
    return (
      <p class="muted">
        This account has no key yet. The first computer you connect creates it and shows a recovery key. Write the recovery key down: it is the only way back if every computer is lost.
      </p>
    );
  return (
    <div class="card scroll-x">
      <table class="t stackable">
        <thead>
          <tr>
            <th>Key</th>
            <th>Used by profiles</th>
            <th>Computers with it</th>
            <th>Computers without it</th>
          </tr>
        </thead>
        <tbody>
          {ids.map((k) => {
            const profs = ov.profiles.filter((p) => !p.deleted_at && p.key_id === k);
            const have = live.filter((d) => (d.key_ids ?? []).includes(k));
            const lack = live.filter((d) => missingKeys(ov, d).includes(k));
            return (
              <tr key={k}>
                <td data-label="Key">
                  <KeyId id={k} /> {ov.account?.primary_key_id === k && <Pill level="info" title="New profiles use this key">Primary</Pill>}{" "}
                  {held?.includes(k) && <Pill level="ok">This computer has it</Pill>}
                  {held && !held.includes(k) && <Pill level="warn">This computer lacks it</Pill>}
                </td>
                <td data-label="Used by profiles">{profs.length === 0 ? <span class="muted">none</span> : profs.map((p) => p.name).join(", ")}</td>
                <td data-label="Computers with it">{have.length === 0 ? <span class="muted">none</span> : have.map((d) => d.name).join(", ")}</td>
                <td data-label="Computers without it">
                  {lack.length === 0 ? <span class="muted">none</span> : lack.map((d) => <Pill key={d.id} level="warn">{d.name}</Pill>)}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

function RenameAccount({ current, onClose }: { current: string; onClose: () => void }) {
  const [name, setName] = useState(current);
  const a = useAction();
  const valid = name.trim().length > 0 && name.trim().length <= 64;
  const save = async () => {
    const ok = await a.run(async () => {
      await remote().renameAccount(name.trim());
      const s = session();
      if (s?.account) setSession({ ...s, account: { ...s.account, name: name.trim() } });
      await refresh();
      return true;
    });
    if (ok) {
      toast("Account renamed to " + name.trim());
      onClose();
    }
  };
  return (
    <Dialog
      title="Rename account"
      onClose={onClose}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            Cancel
          </button>
          <button class="btn primary" onClick={save} disabled={!valid || a.busy || name.trim() === current}>
            {a.busy && <Spinner />} Save
          </button>
        </>
      }
    >
      <label class="field">
        Name
        <input class="input" value={name} maxLength={64} autofocus onInput={(e) => setName((e.target as HTMLInputElement).value)} onKeyDown={(e) => e.key === "Enter" && valid && save()} />
      </label>
      {a.error && <ErrorBox error={a.error} />}
    </Dialog>
  );
}
