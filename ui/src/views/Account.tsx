import { useState } from "preact/hooks";
import { missingKeys } from "../derive";
import { quotaBytes } from "../errors";
import { bytes, plural, shortId } from "../format";
import { isLocal, local, refresh, remote, session, setSession, toast, useAsync, useOverview } from "../store";
import type { DeviceInfo, Overview, PendingVerifier, RecoveryKeyInfo, Usage } from "../types";
import { Banner, ConfirmDialog, Dialog, ErrorBox, Loading, PageHead, Pill, Spinner, useAction } from "../ui";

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
          {q.message} foxsync is checking for an update; you can also run "foxsync update".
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
          <dt>Syncs today</dt>
          <dd data-testid="usage-commits">
            {usage.commits_today} of {usage.commits_per_day_limit} <span class="muted small">(resets at midnight UTC)</span>
          </dd>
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
  if (!ov) return null;
  const acc = ov.account;
  const s = session();
  const live = ov.devices.filter((d) => !d.revoked_at);
  const name = acc?.name ?? s?.account?.name ?? "Account";
  return (
    <>
      <PageHead title="Account" sub="The account these devices and profiles belong to.">
        {!isLocal() && (
          <button class="btn" onClick={() => setRenaming(true)}>
            Rename
          </button>
        )}
      </PageHead>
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
              <dt>Emails on this account</dt>
              <dd>
                {s.email}
                <div class="muted small">
                  Emails are attached and removed by an administrator, not from here.{" "}
                  {s.is_admin && s.account && <a href={`#/admin/accounts/${s.account.id}`}>Open this account in the admin section</a>}
                </div>
              </dd>
            </>
          )}
          <dt>Devices</dt>
          <dd>{plural(live.length, "active device")}</dd>
          <dt>Profiles</dt>
          <dd>{plural(ov.profiles.filter((p) => !p.deleted_at).length, "profile")}</dd>
        </dl>
      </div>

      {isLocal() && <QuotaBanner />}
      <UsageCard usage={acc?.usage} />

      <section class="block" aria-label="Encryption keys">
        <header>
          <h2>Encryption keys</h2>
          <span class="sub">Every profile is encrypted with one of these. The server never sees a key.</span>
        </header>
        {isLocal() && keys.loading && !keys.data && <Loading what="Reading this device's keys…" />}
        {keys.error && <ErrorBox error={keys.error} retry={keys.reload} />}
        {isLocal() && keys.data && keys.data.needs.length > 0 && (
          <div style="margin-bottom:12px">
            <Banner level="warn" title={`${plural(keys.data.needs.length, "profile")} on this account need${keys.data.needs.length === 1 ? "s" : ""} a key this computer does not have`}>
              {keys.data.needs.map((n) => n.name).join(", ")}. Share the key from a device that has it (Devices, Share key) or run <code>foxsync unlock --recovery-key -</code> here.
            </Banner>
          </div>
        )}
        <KeyTable ov={ov} live={live} held={keys.data?.held} />
        {isLocal() && keys.data && keys.data.held.length > 0 && <ShowRecoveryKey />}
      </section>

      {!isLocal() && <PendingVerifiers />}

      {renaming && <RenameAccount current={name} onClose={() => setRenaming(false)} />}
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
        <span class="sub">Old keys have no check value yet. A second device that holds the key sets it by itself; if you trust one device, accept its value here.</span>
      </header>
      {a.error && <ErrorBox error={a.error} />}
      <div class="card pad stack">
        {q.data.map((v) => (
          <div key={v.key_id + v.hash_prefix} class="stack">
            {v.disagree && (
              <Banner level="warn" title="The devices disagree about this key">
                Different devices proposed different check values. Accept one only if you know which device holds the right key.
              </Banner>
            )}
            <div class="row">
              <span>
                Key <KeyId id={v.key_id} />, value <code>{v.hash_prefix}</code>, proposed by <strong>{v.devices.map((d) => d.device_name).join(", ")}</strong> ({plural(v.votes, "device")})
              </span>
              <button class="btn sm" disabled={a.busy} onClick={() => (v.disagree ? setSure(v) : accept(v))}>
                {a.busy && <Spinner />} Accept
              </button>
            </div>
          </div>
        ))}
      </div>
      {sure && (
        <ConfirmDialog
          title="Accept this value although the devices disagree?"
          confirmLabel="Accept this value"
          danger
          onClose={() => setSure(null)}
          onConfirm={async () => {
            await accept(sure);
          }}
        >
          Other devices proposed a different value for this key. Accepting <code>{sure.hash_prefix}</code> decides it for the account.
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
        This account has no key yet. The first device that enrolls creates it and prints a recovery key. Write the recovery key down: it is the only way back if every device is lost.
      </p>
    );
  return (
    <div class="card scroll-x">
      <table class="t stackable">
        <thead>
          <tr>
            <th>Key</th>
            <th>Used by profiles</th>
            <th>Devices with it</th>
            <th>Devices missing it</th>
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
                <td data-label="Devices with it">{have.length === 0 ? <span class="muted">none</span> : have.map((d) => d.name).join(", ")}</td>
                <td data-label="Devices missing it">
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

/** Local mode only: the remote web app never has a key. Confirm, then show the keys with Copy / Save / Hide. */
function ShowRecoveryKey() {
  const [step, setStep] = useState<"closed" | "confirm" | "shown">("closed");
  const [keys, setKeys] = useState<RecoveryKeyInfo[]>([]);
  const [copied, setCopied] = useState("");
  const a = useAction();
  const hide = () => {
    setStep("closed");
    setKeys([]);
    setCopied("");
  };
  const reveal = async () => {
    const r = await a.run(() => local().recoveryKeys());
    if (r) {
      setKeys(r);
      setStep("shown");
    }
  };
  const save = () => {
    const text = keys.map((k) => `${k.primary ? "Primary key" : "Key"} ${k.key_id}\n${k.key}\n`).join("\n");
    const blob = new Blob(["foxsync recovery key\n\n" + text + "\nKeep this file somewhere safe and private (a password manager). Anyone with it and access to your account data can read your synced browser data.\n"], { type: "text/plain" });
    const url = URL.createObjectURL(blob);
    const el = document.createElement("a");
    el.href = url;
    el.download = "foxsync-recovery-key.txt";
    el.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };
  return (
    <div class="card pad" style="margin-top:12px" data-testid="show-recovery">
      <h3 style="margin-top:0">Recovery key</h3>
      {step === "closed" && (
        <>
          <p class="muted">Lost your recovery key? This computer still holds the encryption key, so it can show it again.</p>
          <button class="btn" onClick={() => setStep("confirm")}>
            Show recovery key
          </button>
        </>
      )}
      {step === "confirm" && (
        <>
          <Banner level="warn" title="Anyone with this key and access to your account data can read your profiles">
            Treat it like a master password and store it in a password manager. Make sure nobody is looking at your screen.
          </Banner>
          {a.error && <ErrorBox error={a.error} />}
          <div class="row" style="margin-top:var(--s3)">
            <button class="btn" onClick={hide} disabled={a.busy}>
              Cancel
            </button>
            <button class="btn primary" onClick={reveal} disabled={a.busy}>
              {a.busy && <Spinner />} I understand, show the key
            </button>
          </div>
        </>
      )}
      {step === "shown" && (
        <>
          {keys.map((k) => (
            <div key={k.key_id} style="margin-bottom:12px">
              <div class="muted small">
                {k.primary ? "Primary key" : "Key"} <KeyId id={k.key_id} />
              </div>
              <div class="keybox mono" data-testid="shown-recovery-key" aria-label={`Recovery key ${k.key_id}`}>
                {k.key}
              </div>
              <div class="row" style="margin-top:var(--s2)">
                <button
                  class="btn"
                  onClick={async () => {
                    try {
                      await navigator.clipboard.writeText(k.key);
                      setCopied(k.key_id);
                    } catch {
                      /* select and copy by hand */
                    }
                  }}
                >
                  {copied === k.key_id ? "Copied" : "Copy"}
                </button>
              </div>
            </div>
          ))}
          <div class="row">
            <button class="btn" onClick={save}>
              Save as a file
            </button>
            <button class="btn primary" onClick={hide}>
              Hide
            </button>
          </div>
        </>
      )}
    </div>
  );
}
