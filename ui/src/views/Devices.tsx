import { useState } from "preact/hooks";
import { STALE_DAYS, liveDevices, missingKeys } from "../derive";
import { fingerprintMatches } from "../fingerprint";
import { ENROLL_CODE_MINUTES, OPEN_APP, absTime, fingerprint, plural, webAppUrl } from "../format";
import { backend, isAdmin, isLocal, local, refresh, remote, toast, useAsync, useOverview } from "../store";
import { KeyId } from "./Account";
import { EnterKeyHint } from "./RecoveryKey";
import type { AwaitingDevice, DeviceInfo, Overview, ShareResult } from "../types";
import { clock } from "../format";
import { Banner, ConfirmDialog, ErrorBox, IconChevron, InstallCommands, PageHead, Pill, RefreshBar, Time } from "../ui";
import { GettingStarted } from "./GettingStarted";

export function Devices() {
  const { data: ov, loading, updatedAt } = useOverview();
  const [revoking, setRevoking] = useState<DeviceInfo | null>(null);
  const [wrapping, setWrapping] = useState<AwaitingDevice | null>(null);
  const [shared, setShared] = useState<{ name: string; r: ShareResult } | null>(null);
  const awaiting = useAsync(async () => (isLocal() ? local().awaiting() : []), []);
  const st = useAsync(async () => (isLocal() ? local().status() : null), []);
  const server = st.data?.server ?? "";
  if (!ov) return null;
  const live = ov.devices.filter((d) => !d.revoked_at);
  const gone = ov.devices.filter((d) => d.revoked_at);
  const needKey = live.filter((d) => missingKeys(ov, d).length > 0);
  const awaitMap = new Map((awaiting.data ?? []).map((d) => [d.id, d]));
  const now = ov.now;
  return (
    <>
      <PageHead title="Devices" sub="Computers that sync with this account.">
        <RefreshBar
          onRefresh={() => {
            refresh();
            awaiting.reload();
          }}
          loading={loading || awaiting.loading}
          updatedAt={updatedAt}
        />
      </PageHead>

      {backend.canAdmin ? (
        <section class="block" aria-label="Add a device">
          <header>
            <h2>Add a device</h2>
            <span class="sub">Approves the code a new computer shows</span>
          </header>
          <div class="card pad">
            <p>
              Install foxsync on the new computer with this command. It opens a setup page that shows a code. Type that code here to add the computer to this account. Codes are valid for {ENROLL_CODE_MINUTES} minutes.
            </p>
            <InstallCommands origin={location.origin} />
            <p class="row">
              <a class="btn primary" href="#/enroll">
                Approve a device by code
              </a>
              {isAdmin() && (
                <a class="btn" href="#/admin/enrollments">
                  All pending codes (admin)
                </a>
              )}
            </p>
          </div>
        </section>
      ) : (
        <Banner level="info" title="Approving and revoking happen in the web app">
          For safety these need your Cloudflare Access login, so they are not offered on this computer. Open{" "}
          {webAppUrl(server, "/devices") ? (
            <a href={webAppUrl(server, "/devices")!} target="_blank" rel="noopener">
              Devices in the web app
            </a>
          ) : (
            "Devices in the web app"
          )}{" "}
          to approve a new computer or to revoke one.
        </Banner>
      )}

      {(needKey.length > 0 || shared || awaiting.error) && (
      <section class="block" aria-label="Encryption keys">
        <header>
          <h2>Missing encryption keys</h2>
          <span class="sub">Devices that cannot read some or all of the account's profiles yet</span>
        </header>
        {needKey.length > 0 && (
          <div class="stack">
            {needKey.map((d) => {
              const w = awaitMap.get(d.id);
              return (
                <div class="card pad row" key={d.id}>
                  <div>
                    <strong>{d.name}</strong>
                    <div class="muted small">approved <Time ms={d.created_at} /></div>
                    <div class="small">
                      Missing:{" "}
                      {missingKeys(ov, d).map((k) => (
                        <span key={k}>
                          <KeyId id={k} />{" "}
                        </span>
                      ))}
                    </div>
                  </div>
                  <span class="right row">
                    {isLocal() && d.id === st.data?.device_id ? (
                      <span class="muted small">
                        This computer: <EnterKeyHint />.
                      </span>
                    ) : isLocal() ? (
                      <button class="btn primary" disabled={!w} onClick={() => w && setWrapping(w)} title={w ? undefined : "The server does not list this device as waiting"}>
                        Share key…
                      </button>
                    ) : (
                      <span class="muted small">
                        Open foxsync on an unlocked computer and share the key under Devices, or open foxsync on {d.name}, go to Account and choose Enter recovery key.
                      </span>
                    )}
                  </span>
                </div>
              );
            })}
          </div>
        )}
        {awaiting.error && <ErrorBox error={awaiting.error} retry={awaiting.reload} />}
        {shared && (
          <div style="margin-top:12px">
            <Banner
              level={shared.r.pending ? "info" : shared.r.skipped.length ? "warn" : "ok"}
              title={shared.r.pending ? `The key will be shared with ${shared.name} automatically` : shared.r.skipped.length ? `Shared ${plural(shared.r.shared.length, "key")} with ${shared.name}; ${shared.r.skipped.length} could not be shared` : `${shared.name} can now decrypt your profiles`}
            >
              {shared.r.shared.length > 0 && (
                <div>
                  Shared: {shared.r.shared.map((k) => <KeyId key={k} id={k} />)}
                </div>
              )}
              {shared.r.pending && (
                <div data-testid="share-pending">
                  {shared.name} has not stored its own copy of the key on the server yet. That happens by itself when foxsync runs there. This computer shares the key as soon as it has (for up to 7 days); you do not need to type the fingerprint again.
                </div>
              )}
              {shared.r.skipped.length > 0 && !shared.r.pending && (
                <div>
                  Skipped (this computer does not hold them): {shared.r.skipped.map((k) => <KeyId key={k} id={k} />)}. Run Share key from a computer that has them.
                </div>
              )}
              {(shared.r.codes ?? []).length > 0 && (
                <div data-testid="share-codes">
                  Key check code{(shared.r.codes ?? []).length === 1 ? "" : "s"}:{" "}
                  {(shared.r.codes ?? []).map((c) => (
                    <span key={c.key_id}>
                      <code>{c.code}</code> <span class="muted small">(key {shortKey(c.key_id)})</span>{" "}
                    </span>
                  ))}
                  <div class="small">
                    {shared.name} shows a check code too and asks you to type this one. Confirm there only if they are the same; if they differ, do not confirm.
                  </div>
                </div>
              )}
              {shared.r.notes.map((n) => (
                <div key={n}>{n}</div>
              ))}
            </Banner>
          </div>
        )}
      </section>
      )}

      <section class="block" aria-label="All devices">
        <header>
          <h2>Devices</h2>
          <span class="sub">{plural(live.length, "active device")}</span>
        </header>
        {live.length === 0 ? (
          <GettingStarted what="devices" />
        ) : (
          <div class="card scroll-x">
            <table class="t stackable rows">
              <thead>
                <tr>
                  <th>Device</th>
                  <th>Last seen</th>
                  <th>Version</th>
                  <th>Last synced</th>
                  <th>Profiles</th>
                  <th>State</th>
                  <th />
                  <th />
                </tr>
              </thead>
              <tbody>
                {live.map((d) => {
                  const stale = !!d.last_seen_at && now - d.last_seen_at > STALE_DAYS * 86_400_000;
                  return (
                    <tr key={d.id} class="clickable" data-testid="device-row">
                      <td data-label="Computer">
                        <a class="stretch" href={`#/devices/${encodeURIComponent(d.id)}`} title="Show this device">
                          <strong>{d.name}</strong>
                        </a>
                        <div class="muted small">added <Time ms={d.created_at} /></div>
                        {twinMark(ov, d) && <div class="muted small">fingerprint <code data-testid="device-fingerprint">{twinMark(ov, d)}</code></div>}
                      </td>
                      <td data-label="Last seen">
                        <Time ms={d.last_seen_at} />
                      </td>
                      <td data-label="Version" data-testid={"version-" + d.name}>
                        {d.agent_version ? <span class="mono">{d.agent_version}</span> : <span class="muted" title="Not reported yet: this computer runs a version older than 0.11 or has not connected since.">unknown</span>}
                        {d.too_old_to_sync && (
                          <div>
                            <Pill level="warn">too old to sync</Pill>
                          </div>
                        )}
                      </td>
                      <td data-label="Last synced" data-testid={"last-synced-" + d.name}>
                        {d.last_sync_at ? (
                          <>
                            <Time ms={d.last_sync_at} /> <span class="muted small">({clock(d.last_sync_at)})</span>
                          </>
                        ) : (
                          <span class="muted" title="This computer has not finished a sync that reported to the server yet.">Waiting for its first sync</span>
                        )}
                      </td>
                      <td data-label="Profiles">{d.variants.length}</td>
                      <td data-label="State">
                        <div class="row" style="gap:var(--s2)">
                          {stale ? (
                            <Pill level="warn" title={`This computer has not contacted the server for more than ${STALE_DAYS} days. If it is gone for good, revoke it.`}>
                              Not seen for {STALE_DAYS}+ days
                            </Pill>
                          ) : (
                            <span class="muted small" title="This computer contacted the server recently.">
                              Checking in
                            </span>
                          )}
                          {(d.key_ids ?? []).length === 0 && ov.account && ov.account.key_ids.length > 0 && <Pill level="warn" title="Approved, but it cannot read any profile until an unlocked computer shares the key with it.">Waiting for its key</Pill>}
                          {(d.key_ids ?? []).length > 0 && missingKeys(ov, d).length > 0 && (
                            <Pill level="warn" title={missingKeys(ov, d).join(", ")}>
                              Missing {plural(missingKeys(ov, d).length, "key")}
                            </Pill>
                          )}
                        </div>
                      </td>
                      <td class="act-cell">
                        {backend.canAdmin && (
                          <button class="btn sm danger" onClick={() => setRevoking(d)}>
                            Revoke…
                          </button>
                        )}
                      </td>
                      <td class="chev-cell">
                        <IconChevron class="chev" />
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
                  {d.blocked && <> <Pill level="bad">Blocked by an administrator</Pill></>}
                </li>
              ))}
            </ul>
          </details>
        )}
      </section>

      {revoking && <RevokeDialog d={revoking} onClose={() => setRevoking(null)} />}
      {wrapping && <WrapDialog d={wrapping} onDone={(r) => setShared({ name: wrapping.name, r })} onClose={() => (setWrapping(null), awaiting.reload(), refresh())} />}
    </>
  );
}

export function RevokeDialog({ d, onClose, onDone }: { d: DeviceInfo; onClose: () => void; onDone?: () => void }) {
  const { data: ov } = useOverview();
  const twin = twinMark(ov, d);
  return (
    <ConfirmDialog
      title={`Revoke "${d.name}"?`}
      confirmLabel="Revoke device"
      danger
      onClose={onClose}
      onConfirm={async () => {
        await remote().revoke(d.id);
        await refresh();
        toast(`${d.name} was revoked.`);
        onDone?.();
      }}
    >
      {twin && (
        <p data-testid="revoke-fingerprint">
          Several computers are called {d.name}. This one has the key fingerprint <code>{twin}</code> (on the computer: <code>foxsync status</code>), added {absTime(d.created_at)}.
        </p>
      )}
      <ul class="small">
        <li>Its access and refresh tokens stop working immediately. It can no longer upload or download.</li>
        <li>Files already on that computer stay where they are. Its profiles are not deleted.</li>
        <li>To use it again, {OPEN_APP} on it, press Connect this computer again and approve it. Its profiles and keys stay on it.</li>
        <li>The master encryption key is not rotated. If the computer was lost or stolen, treat your synced data as exposed to whoever has its disk.</li>
      </ul>
    </ConfirmDialog>
  );
}

/** The key fingerprint of a computer whose name another computer of the account also has, else null. */
function twinMark(ov: Overview | null, d: DeviceInfo): string | null {
  return d.pubkey && ov && liveDevices(ov).filter((x) => x.name === d.name).length > 1 ? fingerprint(d.pubkey) : null;
}

const shortKey = (k: string) => k.slice(-8);

function WrapDialog({ d, onClose, onDone }: { d: AwaitingDevice; onClose: () => void; onDone: (r: ShareResult) => void }) {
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
        const r = await local().job<ShareResult>("devices/wrap-key", { device_id: d.id, pubkey: d.pubkey, fingerprint: typed.trim() });
        const res: ShareResult = { ok: !!r?.ok, shared: r?.shared ?? [], skipped: r?.skipped ?? [], notes: r?.notes ?? [], codes: r?.codes ?? [], pending: !!r?.pending };
        onDone(res);
        toast(res.pending ? `${d.name} will get the key automatically.` : res.skipped.length ? `Shared ${res.shared.length} key(s) with ${d.name}; ${res.skipped.length} skipped.` : `${d.name} can now decrypt your profiles.`, res.skipped.length > 0);
      }}
    >
      <p>
        This lets <strong>{d.name}</strong> read your synced profile data. Every account key this computer holds that {d.name} lacks is shared{d.missing && d.missing.length > 0 ? <> ({d.missing.length}: {d.missing.map((k) => shortKey(k)).join(", ")})</> : null}. Only continue if you approved this device and it is yours.
      </p>
      <p>
        On <strong>{d.name}</strong>, the setup screen shows a <em>fingerprint</em> (command line: <code>foxsync status</code> prints it). Type it here. It proves the server has not swapped the device's key for another one. If it does not match, do not share the key.
      </p>
      <p class="muted small">
        The key is encrypted to that device's own public key before it is sent, so the server never sees it.
      </p>
    </ConfirmDialog>
  );
}
