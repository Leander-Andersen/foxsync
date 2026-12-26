import { bytes } from "../../format";
import { Email } from "../../email";
import { DeletionsLink } from "./Deletion";
import { remote, useAsync } from "../../store";
import type { AdminAccountRow } from "../../adminapi/accounts";
import { Empty, ErrorBox, IconChevron, Loading, PageHead, Pill, Spinner, Time } from "../../ui";

const adm = () => remote().admin;

const Emails = ({ list }: { list: string[] }) => (
  <>
    {list.length === 0 ? (
      <span class="muted">none</span>
    ) : (
      list.map((e) => (
        <div key={e}>
          <Email value={e} />
        </div>
      ))
    )}
  </>
);

export function Accounts() {
  const q = useAsync(() => adm().accounts(), []);
  return (
    <>
      <PageHead title="Accounts" sub="Every account on this server. Metadata only: contents are end-to-end encrypted.">
        <DeletionsLink />
        <button class="btn" onClick={q.reload} disabled={q.loading}>
          {q.loading && <Spinner label="Refreshing" />} Refresh
        </button>
      </PageHead>
      {q.error && <ErrorBox error={q.error} retry={q.reload} />}
      {q.loading && !q.data && <Loading what="Loading accounts…" />}
      {q.data && q.data.length === 0 && <Empty title="No accounts yet" />}
      {q.data && q.data.length > 0 && (
        <div class="card scroll-x">
          <table class="t stackable rows" aria-label="Accounts">
            <thead>
              <tr>
                <th>Account</th>
                <th class="col-mail">Emails</th>
                <th>Devices</th>
                <th>Profiles</th>
                <th>Size</th>
                <th>Last seen</th>
                <th>Channel</th>
                <th>State</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {q.data.map((a: AdminAccountRow) => (
                <tr key={a.id} class="clickable" data-testid="account-row">
                  <td data-label="Account">
                    <a class="stretch" href={`#/admin/accounts/${a.id}`} title="Open this account">
                      <strong>{a.name.includes("@") ? <Email value={a.name} /> : a.name}</strong>
                    </a>
                  </td>
                  <td data-label="Emails">
                    <Emails list={a.identities} />
                  </td>
                  <td data-label="Devices">{a.device_count}</td>
                  <td data-label="Profiles">{a.profile_count}</td>
                  <td data-label="Size">{bytes(a.bytes)}</td>
                  <td data-label="Last seen">
                    <Time ms={a.last_seen_at} />
                  </td>
                  <td data-label="Channel" data-testid="account-channel-cell">
                    {a.update_channel ? <Pill level="info">{a.update_channel}</Pill> : <span class="muted small">server</span>}
                  </td>
                  <td data-label="State">{a.disabled_at ? <Pill level="bad">Disabled</Pill> : <span class="muted small">Active</span>}</td>
                  <td class="chev-cell">
                    <IconChevron class="chev" />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </>
  );
}
