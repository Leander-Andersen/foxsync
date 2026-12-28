import { LinuxOnly } from "../linuxonly";
import { useState } from "preact/hooks";
import { STALE_DAYS, missingKeys, variantState } from "../derive";
import { clock, plural } from "../format";
import { backend, isLocal, local, refresh, useAsync, useOverview } from "../store";
import { Chip, Empty, IconChevron, PageHead, Pill, RefreshBar, Time } from "../ui";
import { KeyId } from "./Account";
import { RenameDialog, RevokeDialog, WaitingCode } from "./Devices";
import { VariantState } from "./Overview";
import { ComputerPill, ComputerProblems } from "./health";
import { computerState } from "../health";

/** One computer of the account: when it was last seen and synced, its keys, and the profiles it reports. */
export function Device({ id }: { id: string }) {
  const { data: ov, loading, updatedAt } = useOverview();
  const [revoking, setRevoking] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const st = useAsync(async () => (isLocal() ? local().status() : null), []);
  const keys = useAsync(async () => (isLocal() ? local().keys() : null), []);
  if (!ov) return null;
  const d = ov.devices.find((x) => x.id === id);
  if (!d)
    return (
      <>
        <PageHead title="Computer not found" crumbs={[{ label: "Computers", href: "#/devices" }, { label: "Computer not found" }]} />
        <Empty title="No such computer">
          <p>
            It may have been removed, or this link is from another account. <a href="#/devices">Back to computers</a>.
          </p>
        </Empty>
      </>
    );
  const stale = !!d.last_seen_at && ov.now - d.last_seen_at > STALE_DAYS * 86_400_000;
  const missing = missingKeys(ov, d);
  const names = new Map(ov.profiles.map((p) => [p.id, p]));
  // copies of one synced profile sit together, the profile name shown once
  const vs = d.variants.filter((v) => names.has(v.profile_id) && !names.get(v.profile_id)!.deleted_at).sort((a, b) => names.get(a.profile_id)!.name.localeCompare(names.get(b.profile_id)!.name) || a.profile_id.localeCompare(b.profile_id) || a.family.localeCompare(b.family));
  return (
    <>
      <PageHead
        title={d.name}
        crumbs={[{ label: "Computers", href: "#/devices" }, { label: d.name }]}
        sub={
          <>
            Id <code>{d.id}</code>
          </>
        }
      >
        {d.blocked ? <Pill level="bad">Blocked by an administrator</Pill> : d.revoked_at ? <Pill level="neutral">Removed</Pill> : computerState(d, ov.now).kind !== "server" ? <ComputerPill d={d} now={ov.now} /> : stale ? <Pill level="warn">Not seen for {STALE_DAYS}+ days</Pill> : <span class="muted small">Active</span>}
        <RefreshBar onRefresh={() => refresh()} loading={loading} updatedAt={updatedAt} />
        {d.id === st.data?.device_id && <Pill level="info">This computer</Pill>}
        {!d.revoked_at && (
          <button class="btn" data-testid="device-rename" onClick={() => setRenaming(true)}>
            Rename…
          </button>
        )}
        {backend.canAdmin && !d.revoked_at && (
          <button class="btn danger" data-testid="device-revoke" onClick={() => setRevoking(true)}>
            Remove…
          </button>
        )}
      </PageHead>
      <section class="block" aria-label="Details">
        <div class="card pad">
          <WaitingCode d={d} codes={keys.data?.codes} self={d.id === st.data?.device_id} />
          {!d.revoked_at && <ComputerProblems d={d} now={ov.now} />}
          <dl class="kv">
            <dt>Added</dt>
            <dd>
              <Time ms={d.created_at} /> <span class="muted small">({clock(d.created_at)})</span>
            </dd>
            <dt>Last seen</dt>
            <dd>
              <Time ms={d.last_seen_at} />
            </dd>
            <dt>foxsync version</dt>
            <dd data-testid="device-version">
              {d.agent_version ? <span class="mono">{d.agent_version}</span> : <span class="muted">not reported (older than 0.11, or not connected since)</span>}
              <LinuxOnly v={d.agent_version} />
              {d.agent_version_at ? <span class="muted small"> (as of <Time ms={d.agent_version_at} />)</span> : null}
            </dd>
            <dt>Last synced</dt>
            <dd>{d.last_sync_at ? <Time ms={d.last_sync_at} /> : <span class="muted">never reported</span>}</dd>
            <dt>Encryption keys</dt>
            <dd>
              {(d.key_ids ?? []).length === 0 && !(ov.account?.key_ids ?? []).length ? (
                <span class="muted">none yet</span>
              ) : missing.length === 0 ? (
                <Pill level="ok">Has every key of the account</Pill>
              ) : (
                <>
                  <Pill level="warn">Missing {plural(missing.length, "key")}</Pill>{" "}
                  {missing.map((k) => (
                    <KeyId key={k} id={k} />
                  ))}
                  <div class="muted small">
                    Share the key from <a href="#/devices">Computers</a> on a computer that has it.
                  </div>
                </>
              )}
            </dd>
          </dl>
        </div>
      </section>
      {vs.length > 0 && (
      <section class="block" aria-label="Profiles on this computer">
        <header>
          <h2>Profiles on this computer</h2>
          <span class="sub">{plural(vs.length, "browser profile")} reported</span>
        </header>
        {(
          <div class="card scroll-x">
            <table class="t stackable rows">
              <thead>
                <tr>
                  <th>Synced profile</th>
                  <th>Browser</th>
                  <th>Local name</th>
                  <th>State</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {vs.map((v, i) => (
                  <tr key={v.profile_id + v.family + v.local_name} class={"clickable" + (i > 0 && vs[i - 1]!.profile_id === v.profile_id ? " cont" : "")}>
                    <td data-label="Synced profile">
                      <a class="stretch" href={`#/profile/${v.profile_id}`} title="Open this profile">
                        <span class="nm">{names.get(v.profile_id)!.name}</span>
                      </a>
                    </td>
                    <td data-label="Browser">
                      <Chip family={v.family} />
                    </td>
                    <td data-label="Local name">{v.local_name}</td>
                    <td data-label="State">
                      <div class="row" style="gap:var(--s2)">
                        <VariantState r={{ device: d, v, state: variantState(v, ov.profiles.filter((p) => p.id === v.profile_id).map((profile) => ({ device: d.id, profile }))[0]) }} />
                      </div>
                    </td>
                    <td class="chev-cell">
                      <IconChevron class="chev" />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
      )}
      {renaming && <RenameDialog d={d} onClose={() => setRenaming(false)} />}
      {revoking && <RevokeDialog d={d} onClose={() => setRevoking(false)} onDone={() => (location.hash = "#/devices")} />}
    </>
  );
}
