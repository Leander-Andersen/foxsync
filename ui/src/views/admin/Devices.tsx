import { LinuxOnly } from "../../linuxonly";
import { useState } from "preact/hooks";
import type { AdminDevice, AdminDeviceList, DeviceQuery } from "../../adminapi/devices";
import { plural } from "../../format";
import { ListFoot, SearchBox, useList } from "../../list";
import { remote, setQuery, useRoute } from "../../store";
import { Banner, ErrorBox, IconChevron, Loading, PageHead, Time } from "../../ui";
import { SetUpBlocking } from "./SettingsKey";
import { StatePill, UnblockDialog } from "./deviceParts";

const PAGE = 50;
type Meta = Pick<AdminDeviceList, "counts" | "versions" | "blocking" | "stale_blocks" | "orphan_blocks" | "refused">;

const STATES = [
  ["", "All"],
  ["connected", "Connected"],
  ["revoked", "Removed"],
  ["blocked", "Blocked"],
  ["matches_block", "Looks like a blocked computer"],
  ["stale", "Not seen for 14 days"],
];
const HARDWARE = [
  ["", "All"],
  ["known", "Yes"],
  ["none", "No: nothing sent to know it by"],
  ["virtual", "No: virtual machine"],
];
const SORTS = [
  ["", "Last seen"],
  ["name", "Computer"],
  ["person", "Person"],
];

function Filter({ label, value, options, onChange }: { label: string; value: string; options: string[][]; onChange: (v: string) => void }) {
  return (
    <label class="field">
      {label}
      <select class="input" value={value} onChange={(e) => onChange((e.target as HTMLSelectElement).value)}>
        {options.map(([v, text]) => (
          <option key={v} value={v}>
            {text}
          </option>
        ))}
      </select>
    </label>
  );
}

export function Devices() {
  const { query } = useRoute();
  const get = (k: string) => query.get(k) ?? "";
  const filters: DeviceQuery = { q: get("q"), state: get("state"), version: get("version"), hardware: get("hardware"), sort: get("sort"), account: get("account") };
  const [meta, setMeta] = useState<Meta | null>(null);
  const list = useList<DeviceQuery, AdminDevice>(async (p, cursor) => {
    const r = await remote().admin.devicesPage({ ...p, q: p.q.trim(), limit: PAGE, cursor });
    setMeta(r);
    return r;
  }, filters);
  // only the block of a deleted account is lifted from here; everything else is on the computer's own page
  const [orphan, setOrphan] = useState<AdminDevice | null>(null);
  const rows = list.rows;
  const versions = [["", "All"], ...(meta?.versions ?? []).map((v) => [v, v]), ["unknown", "Unknown"]];
  return (
    <>
      <PageHead title="Computers" sub="Every computer on this server." />
      <div class="filters">
        <SearchBox label="Search computer, name or email address" value={filters.q} onInput={(q) => setQuery({ q })} />
        <Filter label="State" value={filters.state} options={STATES} onChange={(state) => setQuery({ state })} />
        <Filter label="Version" value={filters.version} options={versions} onChange={(version) => setQuery({ version })} />
        <Filter label="Can be blocked" value={filters.hardware} options={HARDWARE} onChange={(hardware) => setQuery({ hardware })} />
        <Filter label="Sort by" value={filters.sort} options={SORTS} onChange={(sort) => setQuery({ sort })} />
      </div>
      {meta && (
        <p class="muted small" data-testid="device-counts">
          {plural(meta.counts.n, "computer")}. {meta.counts.blocked} blocked. {meta.counts.without_hardware} connected without a hardware id.
          {meta.counts.matches_block > 0 && (
            <>
              {" "}
              <a href="#/admin/devices?state=matches_block">{meta.counts.matches_block} connected with the hardware of a blocked computer</a>.
            </>
          )}{" "}
          <a href="#/admin/devices/refused">Turned away{meta.refused ? ` (${meta.refused})` : ""}</a>
        </p>
      )}
      {meta && meta.blocking !== "ok" && (
        <Banner level="info" title="Computers cannot be blocked yet">
          Removing works.{meta.blocking === "invalid_settings_key" && " The key that is set on the server now is not usable."} <SetUpBlocking />
        </Banner>
      )}
      {!!meta?.stale_blocks && (
        <Banner level="bad" title={meta.stale_blocks === 1 ? "1 block does not work now" : `${meta.stale_blocks} blocks do not work now`}>
          {meta.blocking === "ok" ? (
            <>SETTINGS_KEY was changed, so they refuse nobody. Unblock those computers; they can be blocked again once they have been connected and have sent their hardware id.</>
          ) : (
            <>Those computers can be connected again. Whoever runs the server must set the SETTINGS_KEY they were made with.</>
          )}
        </Banner>
      )}
      {filters.account && (
        <p data-testid="one-account">
          Only the computers of {rows?.[0] ? rows[0].account.name || "this account" : "one account"}. <a href="#/admin/devices">Show all computers</a>
        </p>
      )}
      {!!meta?.orphan_blocks.length && (filters.state === "" || filters.state === "blocked") && (
        <section class="block" aria-label="Blocks of deleted accounts">
          <header>
            <h2>Blocked, account deleted</h2>
            <span class="sub">The block stays; nothing about the person does.</span>
          </header>
          <ul class="history">
            {meta.orphan_blocks.map((b) => (
              <li key={b.id} class="row between">
                <span class="wrapany">
                  Blocked by {b.by}, <Time ms={b.at} exact />
                </span>
                <button class="btn sm" onClick={() => setOrphan({ id: b.id, name: "the computer of a deleted account" } as AdminDevice)}>
                  Unblock…
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}
      {list.error && <ErrorBox error={list.error} retry={list.reload} />}
      {rows === null && !list.error && <Loading what="Loading computers…" />}
      {rows?.length === 0 && (
        <p class="muted">{Object.values(filters).some(Boolean) && meta?.counts.n !== 0 ? "No computer matches." : "No computers yet. A computer appears here when somebody connects it."}</p>
      )}
      {!!rows?.length && (
        <div class="card scroll-x">
          <table class="t stackable rows devices" aria-label="Computers">
            <thead>
              <tr>
                <th>Computer</th>
                <th>Person</th>
                <th>Version</th>
                <th>Last seen</th>
                <th>State</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {rows.map((d) => (
                <tr key={d.id} class="clickable">
                  <td data-label="Computer">
                    <a class="stretch" href={`#/admin/devices/${d.id}`}>
                      <strong>{d.name}</strong>
                    </a>
                  </td>
                  <td data-label="Person">{d.account.name || "none"}</td>
                  <td data-label="Version">{d.agent_version ? <span class="mono">{d.agent_version}</span> : <span class="muted">unknown</span>}<LinuxOnly v={d.agent_version} /></td>
                  <td data-label="Last seen">
                    <Time ms={d.last_seen_at} />
                  </td>
                  <td data-label="State">
                    <StatePill d={d} />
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
      {!!rows?.length && <ListFoot shown={rows.length} total={list.total} onMore={list.next ? list.more : undefined} busy={list.loading} size={PAGE} />}
      {orphan && <UnblockDialog d={orphan} others={[]} onClose={() => setOrphan(null)} onDone={list.reload} />}
    </>
  );
}
