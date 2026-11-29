import { useState } from "preact/hooks";
import { STALE_DAYS } from "../derive";
import { fingerprint, fingerprintMatches } from "../fingerprint";
import { plural } from "../format";
import { backend, isLocal, local, refresh, remote, toast, useAsync, useOverview } from "../store";
import type { AwaitingDevice, DeviceInfo, Enrollment } from "../types";
import { Banner, ConfirmDialog, Empty, ErrorBox, PageHead, Pill, Spinner, Time, useAction } from "../ui";

export function Devices() {
  const { data: ov } = useOverview();
  const [revoking, setRevoking] = useState<DeviceInfo | null>(null);
  const [wrapping, setWrapping] = useState<AwaitingDevice | null>(null);
  const awaiting = useAsync(async () => (isLocal() ? local().awaiting() : []), []);
  const st = useAsync(async () => (isLocal() ? local().status() : null), []);
  const server = st.data?.server ?? "";
  if (!ov) return null;
  const live = ov.devices.filter((d) => !d.revoked_at);
  const gone = ov.devices.filter((d) => d.revoked_at);
  const needKey = live.filter((d) => !d.has_wrapped_key);
  const awaitMap = new Map((awaiting.data ?? []).map((d) => [d.id, d]));
  const now = ov.now;
  return (
    <>
      <PageHead title="Devices" sub="Computers that sync with this account." />

      {backend.canAdmin ? (
        <section class="block" aria-label="Waiting to join">
          <header>
            <h2>Waiting to join</h2>
            <span class="sub">Started with foxsync enroll in the last 15 minutes</span>
          </header>
          {ov.enrollments.length === 0 ? (
            <Empty title="Nobody is waiting">
              <p>
                On the new computer run <code>foxsync enroll --server {location.origin}</code>. It prints a code; it appears here within a few seconds. You can also open <code>{location.origin}/app/#/enroll</code> and type the code.
              </p>
            </Empty>
          ) : (
            <div class="stack">
              {ov.enrollments.map((e) => (
                <EnrollmentCard key={e.user_code} e={e} />
              ))}
            </div>
          )}
        </section>
      ) : (
        <Banner level="info" title="Approving and revoking happen in the web app">
          For safety these need your Cloudflare Access login, so they are not offered on this computer. Open{" "}
          {server ? <code>{server}/app/#/devices</code> : "the web app"} to approve a new computer or to revoke one.
        </Banner>
      )}

      <section class="block" aria-label="Encryption keys">
        <header>
          <h2>Waiting for an encryption key</h2>
          <span class="sub">Approved, but cannot read anything yet</span>
        </header>
        {needKey.length === 0 ? (
          <p class="muted">Every approved device has its key.</p>
        ) : (
          <div class="stack">
            {needKey.map((d) => {
              const w = awaitMap.get(d.id);
              return (
                <div class="card pad row" key={d.id}>
                  <div>
                    <strong>{d.name}</strong>
                    <div class="muted small">approved <Time ms={d.created_at} /></div>
                  </div>
                  <span class="right row">
                    {isLocal() ? (
                      <button class="btn primary" disabled={!w} onClick={() => w && setWrapping(w)} title={w ? undefined : "The server does not list this device as waiting"}>
                        Share key…
                      </button>
                    ) : (
                      <span class="muted small">Run <code>foxsync ui</code> on an unlocked computer, or enter the recovery key on {d.name}.</span>
                    )}
                  </span>
                </div>
              );
            })}
          </div>
        )}
        {awaiting.error && <ErrorBox error={awaiting.error} retry={awaiting.reload} />}
      </section>

      <section class="block" aria-label="All devices">
        <header>
          <h2>Devices</h2>
          <span class="sub">{plural(live.length, "active device")}</span>
        </header>
        {live.length === 0 ? (
          <Empty title="No devices yet">
            <p>Enroll the first computer to start syncing.</p>
          </Empty>
        ) : (
          <div class="card scroll-x">
            <table class="t stackable">
              <thead>
                <tr>
                  <th>Device</th>
                  <th>Last seen</th>
                  <th>Profiles</th>
                  <th>State</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {live.map((d) => {
                  const stale = !!d.last_seen_at && now - d.last_seen_at > STALE_DAYS * 86_400_000;
                  return (
                    <tr key={d.id}>
                      <td data-label="Device">
                        <strong>{d.name}</strong>
                        <div class="muted small">added <Time ms={d.created_at} /></div>
                      </td>
                      <td data-label="Last seen">
                        <Time ms={d.last_seen_at} />
                      </td>
                      <td data-label="Profiles">{d.variants.length}</td>
                      <td data-label="State">
                        <div class="row" style="gap:6px">
                          {stale ? <Pill level="warn">Not seen for {STALE_DAYS}+ days</Pill> : <Pill level="ok">Active</Pill>}
                          {!d.has_wrapped_key && <Pill level="warn">No key yet</Pill>}
                        </div>
                      </td>
                      <td>
                        {backend.canAdmin && (
                          <button class="btn sm danger" onClick={() => setRevoking(d)}>
                            Revoke…
                          </button>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
        {gone.length > 0 && (
          <details style="margin-top:12px">
            <summary>{plural(gone.length, "revoked device")}</summary>
            <ul>
              {gone.map((d) => (
                <li key={d.id}>
                  {d.name} <span class="muted small">revoked <Time ms={d.revoked_at} /></span>
                </li>
              ))}
            </ul>
          </details>
        )}
      </section>

      {revoking && (
        <ConfirmDialog
          title={`Revoke "${revoking.name}"?`}
          confirmLabel="Revoke device"
          danger
          onClose={() => setRevoking(null)}
          onConfirm={async () => {
            await remote().revoke(revoking.id);
            await refresh();
            toast(`${revoking.name} was revoked.`);
          }}
        >
          <ul class="small">
            <li>Its access and refresh tokens stop working immediately. It can no longer upload or download.</li>
            <li>Files already on that computer stay where they are. Its profiles are not deleted.</li>
            <li>To use it again it has to enroll from scratch and be approved again.</li>
            <li>The master encryption key is not rotated. If the computer was lost or stolen, treat your synced data as exposed to whoever has its disk.</li>
          </ul>
        </ConfirmDialog>
      )}
      {wrapping && <WrapDialog d={wrapping} onClose={() => (setWrapping(null), awaiting.reload(), refresh())} />}
    </>
  );
}

function EnrollmentCard({ e }: { e: Enrollment }) {
  const a = useAction();
  const decide = async (approve: boolean) => {
    const ok = await a.run(async () => {
      await (approve ? remote().approve(e.user_code) : remote().deny(e.user_code));
      await refresh();
      return true;
    });
    if (ok) toast(approve ? `${e.name} approved.` : `${e.name} denied.`);
  };
  return (
    <div class="card pad">
      <div class="row">
        <span class="code-box" aria-label={`Code ${e.user_code.split("").join(" ")}`}>{e.user_code}</span>
        <div>
          <strong>{e.name}</strong>
          <div class="muted small">
            asked <Time ms={e.created_at} /> · key <code>{fingerprint(e.pubkey)}</code>
          </div>
        </div>
        <span class="right row">
          <button class="btn danger" disabled={a.busy} onClick={() => decide(false)}>
            Deny
          </button>
          <button class="btn primary" disabled={a.busy} onClick={() => decide(true)}>
            {a.busy && <Spinner />} Approve
          </button>
        </span>
      </div>
      <p class="muted small" style="margin-top:8px">
        Only approve if this exact code is shown in the terminal of a computer you are setting up right now.
      </p>
      {a.error && <ErrorBox error={a.error} />}
    </div>
  );
}

function WrapDialog({ d, onClose }: { d: AwaitingDevice; onClose: () => void }) {
  return (
    <ConfirmDialog
      title={`Share the encryption key with "${d.name}"`}
      confirmLabel="Share key"
      onClose={onClose}
      entry={{
        label: `Key fingerprint shown on ${d.name}`,
        placeholder: "XXXX-XXXX-XXXX-XXXX",
        hint: "This is not the fingerprint of the key the server lists for that device. Check it again on the device.",
        match: (typed) => fingerprintMatches(d.pubkey, typed),
      }}
      onConfirm={async (typed) => {
        await local().job("devices/wrap-key", { device_id: d.id, pubkey: d.pubkey, fingerprint: typed.trim() });
        toast(`${d.name} can now decrypt your profiles.`);
      }}
    >
      <p>
        This lets <strong>{d.name}</strong> read all your synced profile data. Only continue if you approved this device and it is yours.
      </p>
      <p>
        On <strong>{d.name}</strong>, <code>foxsync enroll</code> printed a <em>Key fingerprint</em> (<code>foxsync status</code> shows it again). Type it here. It proves the server has not swapped the device's key for another one. If it does not match, do not share the key.
      </p>
      <p class="muted small">
        The key is encrypted to that device's own public key before it is sent, so the server never sees it.
      </p>
    </ConfirmDialog>
  );
}
