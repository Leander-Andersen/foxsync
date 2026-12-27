import { useState } from "preact/hooks";
import type { AdminDevice, AdminDeviceList, DeviceQuery } from "../../adminapi/devices";
import { absTime, plural } from "../../format";
import { ListFoot, SearchBox, useList } from "../../list";
import { remote, setQuery, useRoute } from "../../store";
import { Banner, ErrorBox, IconChevron, Loading, PageHead, Time, useAction } from "../../ui";
import { BlockDialog, RevokeDialog, StatePill, UnblockDialog, hardwareText } from "./deviceParts";

const PAGE = 50;
type Meta = Pick<AdminDeviceList, "counts" | "versions" | "blocking" | "stale_blocks" | "orphan_blocks" | "refused">;
type Action = { kind: "revoke" | "block" | "unblock"; d: AdminDevice };

const STATES = [
  ["", "All"],
  ["connected", "Connected"],
  ["revoked", "Revoked"],
  ["blocked", "Blocked"],
  ["matches_block", "Connected, same as a blocked one"],
  ["stale", "Not seen for 14 days"],
];
const HARDWARE = [
  ["", "All"],
  ["known", "Known"],
  ["none", "Not sent"],
  ["virtual", "Virtual machine"],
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
  const [action, setAction] = useState<Action | null>(null);
  const [others, setOthers] = useState<{ id: string; name: string }[]>([]);
  const failed = useAction();
  const close = () => setAction(null);
  const open = async (kind: Action["kind"], d: AdminDevice) => {
    // unblocking asks first which other blocks refuse the same hardware
    if (kind === "unblock") {
      // without them the dialog would show too few blocks, so it does not open
      const det = await failed.run(() => remote().admin.device(d.id));
      if (!det) return;
      setOthers(det.block_matches);
    }
    setAction({ kind, d });
  };
  const rows = list.rows;
  const versions = [["", "All"], ...(meta?.versions ?? []).map((v) => [v, v]), ["unknown", "Unknown"]];
  return (
    <>
      <PageHead title="Devices" sub="Every computer on this server." />
      <div class="filters">
        <SearchBox label="Search computer, name or email" value={filters.q} onInput={(q) => setQuery({ q })} />
        <Filter label="State" value={filters.state} options={STATES} onChange={(state) => setQuery({ state })} />
        <Filter label="Version" value={filters.version} options={versions} onChange={(version) => setQuery({ version })} />
        <Filter label="Hardware id" value={filters.hardware} options={HARDWARE} onChange={(hardware) => setQuery({ hardware })} />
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
          <a href="#/admin/devices/refused">Refused computers{meta.refused ? ` (${meta.refused})` : ""}</a>
        </p>
      )}
      {meta && meta.blocking !== "ok" && (
        <Banner level="info" title="Computers cannot be blocked on this server yet">
          Revoking works. For blocking, whoever runs the server sets the secret SETTINGS_KEY (32 random bytes in base64): <code>npx wrangler secret put SETTINGS_KEY</code>
          {meta.blocking === "invalid_settings_key" && " (the one that is set now is not usable)"}.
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
                  Blocked by {b.by}, {absTime(b.at)}
                </span>
                <button class="btn sm" onClick={() => (setOthers([]), setAction({ kind: "unblock", d: { id: b.id, name: "the computer of a deleted account" } as AdminDevice }))}>
                  Unblock…
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}
      {failed.error && <ErrorBox error={failed.error} what="Could not look up the blocks of that computer" />}
      {list.error && <ErrorBox error={list.error} retry={list.reload} />}
      {rows === null && !list.error && <Loading what="Loading computers…" />}
      {rows?.length === 0 && <p class="muted">No computer matches.</p>}
      {!!rows?.length && (
        <div class="card scroll-x">
          <table class="t stackable rows devices" aria-label="Devices">
            <thead>
              <tr>
                <th>Computer</th>
                <th>Person</th>
                <th>Version</th>
                <th>Last seen</th>
                <th>State</th>
                <th>Hardware id</th>
                <th />
                <th />
              </tr>
            </thead>
            <tbody>
              {rows.map((d) => (
                <tr key={d.id} class="clickable">
                  <td data-label="Computer">
                    <a class="stretch wrapany" href={`#/admin/devices/${d.id}`}>
                      <strong>{d.name}</strong>
                    </a>
                  </td>
                  <td data-label="Person">{d.account.name || "none"}</td>
                  <td data-label="Version">{d.agent_version ? <span class="mono">{d.agent_version}</span> : <span class="muted">unknown</span>}</td>
                  <td data-label="Last seen">
                    <Time ms={d.last_seen_at} />
                  </td>
                  <td data-label="State">
                    <StatePill d={d} />
                  </td>
                  <td data-label="Hardware id">{hardwareText(d)}</td>
                  <td class="act-cell row-actions">
                    <div class="row">
                      {!d.revoked_at && (
                        <button class="btn sm danger" aria-label={`Revoke ${d.name}`} onClick={() => open("revoke", d)}>
                          Revoke…
                        </button>
                      )}
                      <button class={"btn sm" + (d.blocked ? "" : " danger")} aria-label={`${d.blocked ? "Unblock" : "Block"} ${d.name}`} onClick={() => open(d.blocked ? "unblock" : "block", d)}>
                        {d.blocked ? "Unblock…" : "Block…"}
                      </button>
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
      {!!rows?.length && <ListFoot shown={rows.length} total={list.total} onMore={list.next ? list.more : undefined} busy={list.loading} size={PAGE} />}
      {action?.kind === "revoke" && <RevokeDialog d={action.d} onClose={close} onDone={list.reload} />}
      {action?.kind === "block" && <BlockDialog id={action.d.id} onClose={close} onDone={list.reload} />}
      {action?.kind === "unblock" && <UnblockDialog d={action.d} others={others} onClose={close} onDone={list.reload} />}
    </>
  );
}
