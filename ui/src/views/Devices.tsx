import { LinuxOnly } from "../linuxonly";
import { Fragment } from "preact";
import { useState } from "preact/hooks";
import { STALE_DAYS, awaitingCode, liveDevices, maybeOnlyKey, missingKeys } from "../derive";
import { fingerprintMatches } from "../fingerprint";
import { ENROLL_CODE_MINUTES, OPEN_APP, fingerprint, plural, webAppUrl } from "../format";
import { backend, isAdmin, isLocal, local, refresh, remote, toast, useAsync, useOverview } from "../store";
import { KeyId } from "./Account";
import { EnterKeyHint } from "./RecoveryKey";
import type { AwaitingDevice, DeviceInfo, Overview, ShareResult } from "../types";
import { clock } from "../format";
import { Banner, ConfirmDialog, ErrorBox, IconChevron, PageHead, Pill, RefreshBar, Time } from "../ui";
import { GettingStarted } from "./GettingStarted";
import { ComputerPill, ComputerProblems } from "./health";
import { computerState } from "../health";
import { InstallCommands } from "./Install";

export function Devices() {
  const { data: ov, loading, updatedAt } = useOverview();
  const [revoking, setRevoking] = useState<DeviceInfo | null>(null);
  const [wrapping, setWrapping] = useState<AwaitingDevice | null>(null);
  const [shared, setShared] = useState<{ name: string; r: ShareResult } | null>(null);
  const awaiting = useAsync(async () => (isLocal() ? local().awaiting() : []), []);
  const st = useAsync(async () => (isLocal() ? local().status() : null), []);
  const keys = useAsync(async () => (isLocal() ? local().keys() : null), [ov?.devices.map((d) => (d.key_ids ?? []).join()).join(" ")]);
  const [renaming, setRenaming] = useState<DeviceInfo | null>(null);
  const server = st.data?.server ?? "";
  if (!ov)
    return (
      <>
        <PageHead title="Computers" sub="The list of computers is kept on the server." />
        {isLocal() && st.data?.device_name && (
          <p>
            This computer: <strong>{st.data.device_name}</strong>
          </p>
        )}
      </>
    );
  const live = ov.devices.filter((d) => !d.revoked_at);
  const gone = ov.devices.filter((d) => d.revoked_at);
  const needKey = live.filter((d) => missingKeys(ov, d).length > 0);
  const awaitMap = new Map((awaiting.data ?? []).map((d) => [d.id, d]));
  const now = ov.now;
  return (
    <>
      <PageHead title="Computers" sub="Computers that sync with this account.">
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
        live.length > 0 && <section class="block" aria-label="Add a computer">
          <header>
            <h2>Add a computer</h2>
            <span class="sub">Approves the code a new computer shows</span>
          </header>
          <div class="card pad">
            <p>
              Install foxsync on the new computer. It opens a setup page that shows a code. Type that code here to add the computer to this account. Codes are valid for {ENROLL_CODE_MINUTES} minutes.
            </p>
            <InstallCommands origin={location.origin} />
            <p class="row">
              <a class="btn primary" href="#/enroll">
                Approve a computer by code
              </a>
              {isAdmin() && (
                <a class="btn" href="#/admin/enrollments">
                  All computers waiting for approval (admin)
                </a>
              )}
            </p>
          </div>
        </section>
      ) : (
        <Banner level="info" title="To add or remove a computer, sign in on the website">
          {webAppUrl(server, "/devices") && (
            <p>
              <a class="btn" href={webAppUrl(server, "/devices")!} target="_blank" rel="noopener">
                Open Computers on the website
              </a>
            </p>
          )}
        </Banner>
      )}

      {(needKey.length > 0 || shared || awaiting.error) && (
      <section class="block" aria-label="Encryption keys">
        <header>
          <h2>Missing encryption keys</h2>
          <span class="sub">Computers that cannot read some or all of the account's profiles yet</span>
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
                      <button class="btn primary" disabled={!w} onClick={() => w && setWrapping({ ...w, name: d.name })} title={w ? undefined : "The server does not list this computer as waiting"}>
                        Share key…
                      </button>
                    ) : (
                      <span class="muted small">
                        Open foxsync on a computer that has the key and choose Share key under Computers. Or open foxsync on {d.name}, go to Account and choose Enter recovery key.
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
              title={shared.r.pending ? `${shared.name} gets access automatically` : shared.r.skipped.length ? `Shared ${plural(shared.r.shared.length, "key")} with ${shared.name}; ${shared.r.skipped.length} could not be shared` : `The key was sent to ${shared.name}`}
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
                  Now type this code on {shared.name}:{" "}
                  {(shared.r.codes ?? []).map((c) => (
                    <code class="checkcode" key={c.key_id}>
                      {c.code}{" "}
                    </code>
                  ))}
                  <div class="small">If {shared.name} refuses it although you typed it right, stop and tell your administrator.</div>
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

      <section class="block" aria-label="All computers">
        <header>
          <h2>Computers</h2>
          <span class="sub">{plural(live.length, "computer")}</span>
        </header>
        {live.length === 0 ? (
          <GettingStarted what="devices" />
        ) : (
          <div class="card scroll-x">
            <table class="t stackable rows">
              <thead>
                <tr>
                  <th>Computer</th>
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
                    <Fragment key={d.id}>
                    <tr class="clickable" data-testid="device-row">
                      <td data-label="Computer">
                        <a class="stretch" href={`#/devices/${encodeURIComponent(d.id)}`} title="Show this computer">
                          <strong>{d.name}</strong>
                        </a>
                        {d.id === st.data?.device_id && (
                          <>
                            {" "}
                            <Pill level="info">This computer</Pill>
                          </>
                        )}
                        <div class="muted small">added <Time ms={d.created_at} /></div>
                        {twinMark(ov, d) && <div class="muted small">code <code data-testid="device-fingerprint">{twinMark(ov, d)}</code></div>}
                        <WaitingCode d={d} codes={keys.data?.codes} self={d.id === st.data?.device_id} />
                      </td>
                      <td data-label="Last seen">
                        <Time ms={d.last_seen_at} />
                      </td>
                      <td data-label="Version" data-testid={"version-" + d.name}>
                        {d.agent_version ? <span class="mono">{d.agent_version}</span> : <span class="muted" title="Not reported yet: this computer runs a version older than 0.11 or has not connected since.">unknown</span>}
                        <LinuxOnly v={d.agent_version} />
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
                          <ComputerPill d={d} now={now} />
                          {computerState(d, now).kind !== "server" ? null : stale ? (
                            <Pill level="warn" title={`This computer has not contacted the server for more than ${STALE_DAYS} days. If it is gone for good, remove it.`}>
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
                        <div class="row" style="gap:var(--s2)">
                          <button class="btn sm" aria-label={`Rename ${d.name}`} onClick={() => setRenaming(d)}>
                            Rename…
                          </button>
                          {backend.canAdmin && (
                            <button class="btn sm danger" onClick={() => setRevoking(d)}>
                              Remove…
                            </button>
                          )}
                        </div>
                      </td>
                      <td class="chev-cell">
                        <IconChevron class="chev" />
                      </td>
                    </tr>
                    {computerState(d, now).problems.length > 0 && (
                      <tr class="cont why">
                        <td colSpan={8}>
                          <ComputerProblems d={d} now={now} />
                        </td>
                      </tr>
                    )}
                    </Fragment>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
        {gone.length > 0 && (
          <details style="margin-top:12px">
            <summary>{plural(gone.length, "removed computer")}</summary>
            <ul>
              {gone.map((d) => (
                <li key={d.id}>
                  {d.name} <span class="muted small">removed <Time ms={d.revoked_at} /></span>
                  {d.blocked && <> <Pill level="bad">Blocked by an administrator</Pill></>}
                </li>
              ))}
            </ul>
          </details>
        )}
      </section>

      {renaming && <RenameDialog d={renaming} onClose={() => setRenaming(null)} />}
      {revoking && <RevokeDialog d={revoking} onClose={() => setRevoking(null)} />}
      {wrapping && <WrapDialog d={wrapping} onDone={(r) => setShared({ name: wrapping.name, r })} onClose={() => (setWrapping(null), awaiting.reload(), refresh())} />}
    </>
  );
}

export function RevokeDialog({ d, onClose, onDone }: { d: DeviceInfo; onClose: () => void; onDone?: () => void }) {
  const { data: ov } = useOverview();
  const twin = twinMark(ov, d);
  const only = !!ov && maybeOnlyKey(ov, d);
  const [sure, setSure] = useState(false);
  return (
    <ConfirmDialog
      title={`Remove ${d.name}?`}
      confirmLabel="Remove computer"
      danger
      blocked={only && !sure}
      onClose={onClose}
      onConfirm={async () => {
        await remote().revoke(d.id);
        await refresh();
        toast(`${d.name} was removed.`);
        onDone?.();
      }}
    >
      {only && (
        <div class="banner bad" role="alert" data-testid="only-key">
          <div>
            <div class="t">This may be the only computer with your key.</div>
            <div class="d">
              <p>Without your recovery key, nobody can open your synced profiles after this. Is the computer still working? Open foxsync on it, go to Account and save the recovery key first.</p>
              <label class="row check" style="flex-wrap:nowrap;align-items:flex-start">
                <input type="checkbox" checked={sure} onChange={(e) => setSure((e.target as HTMLInputElement).checked)} />
                <span>I have the recovery key, or I do not need the synced copy.</span>
              </label>
            </div>
          </div>
        </div>
      )}
      {twin && (
        <p data-testid="revoke-fingerprint">
          Several computers are called {d.name}. This one was added <Time ms={d.created_at} exact /> and has the code <code>{twin}</code>.
        </p>
      )}
      <p>It stops syncing at once. Its browsers keep what they have. You can connect it again later: {OPEN_APP} and press Connect this computer again.</p>
      <p>
        <strong>Was it stolen?</strong> Whoever has it can read what was synced to it until now. Change the passwords of accounts that matter.
      </p>
    </ConfirmDialog>
  );
}

export function RenameDialog({ d, onClose }: { d: DeviceInfo; onClose: () => void }) {
  const [name, setName] = useState(d.name);
  const n = name.trim();
  return (
    <ConfirmDialog
      title={`Rename ${d.name}`}
      confirmLabel="Save name"
      blocked={!n || n === d.name}
      onClose={onClose}
      onConfirm={async () => {
        await backend.renameDevice(d.id, n);
        await refresh();
        toast(`Renamed to ${n}.`);
      }}
    >
      <label class="field">
        Name of the computer
        <input class="input" value={name} maxLength={64} data-testid="rename-computer" autofocus onInput={(e) => setName((e.target as HTMLInputElement).value)} />
      </label>
      <p class="muted small">Choose a name you will recognise, like Laptop.</p>
    </ConfirmDialog>
  );
}

/** A computer that was sent the key and has not taken it into use: the code to type there, where this app has it. */
export function WaitingCode({ d, codes, self }: { d: DeviceInfo; codes?: { key_id: string; code: string }[]; self?: boolean }) {
  const waiting = awaitingCode(d);
  if (self || waiting.length === 0) return null;
  const mine = (codes ?? []).filter((c) => waiting.includes(c.key_id));
  return (
    <div class="small waiting-code" data-testid="waiting-code">
      {mine.length ? (
        <>
          Waiting for you to type this code on {d.name}:{" "}
          {mine.map((c) => (
            <code class="checkcode" key={c.key_id}>
              {c.code}{" "}
            </code>
          ))}
        </>
      ) : (
        <>Waiting for a code to be typed on {d.name}. {isLocal() ? "Open foxsync on a computer that has the key to see the code." : "Open foxsync on a computer that has the key: it shows the code under Computers."}</>
      )}
    </div>
  );
}

/** The key fingerprint of a computer whose name another computer of the account also has, else null. */
function twinMark(ov: Overview | null, d: DeviceInfo): string | null {
  return d.pubkey && ov && liveDevices(ov).filter((x) => x.name === d.name).length > 1 ? fingerprint(d.pubkey) : null;
}

function WrapDialog({ d, onClose, onDone }: { d: AwaitingDevice; onClose: () => void; onDone: (r: ShareResult) => void }) {
  return (
    <ConfirmDialog
      title={`Give ${d.name} access to your profiles?`}
      confirmLabel="Share key"
      onClose={onClose}
      entry={{
        label: `Code shown on ${d.name}`,
        placeholder: "XXXX-XXXX-XXXX-XXXX",
        hint: `This is not the code of ${d.name}. Look there again. If it really differs, stop and tell your administrator.`,
        match: (typed) => fingerprintMatches(d.pubkey, typed),
      }}
      onConfirm={async (typed) => {
        const r = await local().job<ShareResult>("devices/wrap-key", { device_id: d.id, pubkey: d.pubkey, fingerprint: typed.trim() });
        const res: ShareResult = { ok: !!r?.ok, shared: r?.shared ?? [], skipped: r?.skipped ?? [], notes: r?.notes ?? [], codes: r?.codes ?? [], pending: !!r?.pending };
        onDone(res);
        toast(res.pending ? `${d.name} gets access automatically.` : res.skipped.length ? `Shared ${res.shared.length} key(s) with ${d.name}; ${res.skipped.length} skipped.` : `The key was sent to ${d.name}.`, res.skipped.length > 0);
      }}
    >
      <p>
        On <strong>{d.name}</strong>, foxsync shows a code. Type it here.
      </p>
      <p class="muted small">{d.name} can then read everything in your synced profiles. Only go on if the computer is yours.</p>
    </ConfirmDialog>
  );
}
