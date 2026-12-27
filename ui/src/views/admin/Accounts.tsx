import { bytes } from "../../format";
import { quotaBytes } from "../../errors";
import { Email } from "../../email";
import { DeletionsLink } from "./Deletion";
import { ListFoot, SearchBox, useList } from "../../list";
import { remote } from "../../store";
import type { AccountSort, AccountState, AdminAccountRow } from "../../adminapi/accounts";
import { Empty, ErrorBox, IconChevron, Loading, PageHead, Pill, Spinner, Time } from "../../ui";
import { once, useFilters } from "./filters";

const adm = () => remote().admin;
const PAGE = 50;

const STATES: [AccountState, string][] = [["", "All"], ["active", "Active"], ["disabled", "Disabled"], ["deleting", "Being deleted"]];
const SORTS: [AccountSort, string][] = [["name", "Name"], ["seen", "Last seen"], ["storage", "Storage"], ["created", "Created"]];

export function AccountState({ a }: { a: { disabled_at: number | null; deleting_at?: number | null } }) {
  if (a.deleting_at) return <Pill level="bad">Being deleted</Pill>;
  if (a.disabled_at) return <Pill level="bad">Disabled</Pill>;
  return <span class="muted small">Active</span>;
}

/** Name with the address under it. An account named by its address shows it once, as the name. */
function AccountName({ a }: { a: AdminAccountRow }) {
  const rest = a.identities.filter((e) => e !== a.name);
  // the line under the name: another address, unless the name already is one of them
  const shown = rest.length === a.identities.length ? rest[0] : undefined;
  const more = rest.length - (shown ? 1 : 0);
  return (
    <td data-label="Account" class="acc-name">
      <a class="stretch" href={`#/admin/accounts/${a.id}`} title="Open this account">
        <strong>{a.name.includes("@") ? <Email value={a.name} /> : a.name}</strong>
      </a>
      <div class="small muted">
        {a.identities.length === 0 && "no address"}
        {shown && <Email value={shown} />}
        {more > 0 && (
          <span class="nowrap" title={rest.slice(shown ? 1 : 0).join(", ")}>
            {" "}
            +{more}
          </span>
        )}
      </div>
    </td>
  );
}

export function Accounts() {
  const [f, setF] = useFilters(["q", "state", "sort"] as const);
  const state = (STATES.some(([v]) => v === f.state) ? f.state : "") as AccountState;
  const sort = (SORTS.some(([v]) => v === f.sort) ? f.sort : "name") as AccountSort;
  const list = useList<{ q: string; state: AccountState; sort: AccountSort }, AdminAccountRow>((p, cursor) => adm().accountsPage({ ...p, q: p.q.trim(), limit: PAGE, cursor }), { q: f.q, state, sort });
  const rows = list.rows && once(list.rows, (a) => a.id);
  const filtered = f.q !== "" || state !== "";
  return (
    <>
      <PageHead title="Accounts" sub="Everybody who uses this server. You can see names and sizes, never what is in a profile.">
        <DeletionsLink />
        <button class="btn" onClick={list.reload} disabled={list.loading}>
          {list.loading && <Spinner label="Loading" />} Refresh
        </button>
      </PageHead>
      <div class="filters">
        <SearchBox label="Search name or email address" value={f.q} onInput={(q) => setF({ q })} />
        <label>
          State
          <select class="input" value={state} onChange={(e) => setF({ state: (e.target as HTMLSelectElement).value })}>
            {STATES.map(([v, l]) => (
              <option key={v} value={v}>
                {l}
              </option>
            ))}
          </select>
        </label>
        <label>
          Sort by
          <select class="input" value={sort} onChange={(e) => setF({ sort: (e.target as HTMLSelectElement).value })}>
            {SORTS.map(([v, l]) => (
              <option key={v} value={v}>
                {l}
              </option>
            ))}
          </select>
        </label>
      </div>
      {list.error && <ErrorBox error={list.error} retry={list.reload} what="The accounts could not be loaded" />}
      {!rows && !list.error && <Loading what="Loading accounts…" />}
      {rows && rows.length === 0 && !list.loading && !list.error && (
        <Empty title={filtered ? "No account matches" : "No accounts yet"}>
          {filtered ? (
            <>
              <p>Try fewer words, or part of the address.</p>
              <button class="btn" onClick={() => setF({ q: "", state: "" })}>
                Show all accounts
              </button>
            </>
          ) : (
            <p>
              An account appears when you approve a <a href="#/admin/signups">sign-up request</a>, or when you <a href="#/admin/invites">invite somebody</a>.
            </p>
          )}
        </Empty>
      )}
      {rows && rows.length > 0 && (
        <>
          <p class="muted small" aria-live="polite">
            {list.total} {list.total === 1 ? "account" : "accounts"}
            {filtered ? " found" : ""}
          </p>
          <div class="card wide">
            <table class="t rows accounts" aria-label="Accounts">
              <thead>
                <tr>
                  <th>Name / email address</th>
                  <th>Computers</th>
                  <th>Profiles</th>
                  <th>Storage</th>
                  <th>Last seen</th>
                  <th>State</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {rows.map((a) => (
                  <tr key={a.id} class="clickable" data-testid="account-row">
                    <AccountName a={a} />
                    <td data-label="Computers">{a.device_count}</td>
                    <td data-label="Profiles">{a.profile_count}</td>
                    <td data-label="Storage">
                      {a.limit_bytes === undefined ? (
                        bytes(a.bytes)
                      ) : (
                        <>
                          {quotaBytes(a.used_bytes ?? a.bytes)} <span class="of small muted">of {quotaBytes(a.limit_bytes)}</span>
                        </>
                      )}
                    </td>
                    <td data-label="Last seen">
                      <Time ms={a.last_seen_at} />
                    </td>
                    <td data-label="State">
                      <AccountState a={a} />
                      {a.update_channel && (
                        <div data-testid="account-channel-cell">
                          <Pill level="info" title="Update channel set for this account">
                            {a.update_channel}
                          </Pill>
                        </div>
                      )}
                    </td>
                    <td class="chev-cell">
                      <IconChevron class="chev" />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <ListFoot shown={rows.length} total={list.total} size={PAGE} busy={list.loading} onMore={list.next ? list.more : undefined} />
        </>
      )}
    </>
  );
}
