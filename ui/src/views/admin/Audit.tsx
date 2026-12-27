import { useRef, useState } from "preact/hooks";
import { absTime } from "../../format";
import { Email } from "../../email";
import { AccountPicker, ListFoot, SearchBox, useList } from "../../list";
import { remote, useAsync } from "../../store";
import type { AuditActions, AuditEntry, AuditFilter } from "../../adminapi/audit";
import { Empty, ErrorBox, Loading, PageHead, Spinner } from "../../ui";
import { about, detailWords, who, type Named } from "./auditText";
import { once, useFilters } from "./filters";

const adm = () => remote().admin;
const PAGE = 50;
const DAY = 24 * 3600_000;
const STANDARD = "90";
const RANGES: [string, string, string][] = [
  ["7", "Last 7 days", "the last 7 days"],
  ["30", "Last 30 days", "the last 30 days"],
  ["90", "Last 90 days", "the last 90 days"],
  ["365", "Last year", "the last year"],
  ["all", "All time", "all time"],
  ["dates", "Between two dates", "the chosen dates"],
];
const KEYS = ["q", "action", "person", "account", "range", "from", "to"] as const;
type Filters = Record<(typeof KEYS)[number], string>;

/** The start (or the end) of a day of the date field, in this browser's time zone. */
function dayMs(day: string, end: boolean): number | undefined {
  const m = /^(\d{4})-(\d\d)-(\d\d)$/.exec(day);
  if (!m) return undefined;
  const ms = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]) + (end ? 1 : 0)).getTime() - (end ? 1 : 0);
  return ms >= 0 ? ms : undefined;
}

function request(f: Filters): AuditFilter {
  const out: AuditFilter = { q: f.q.trim(), action: f.action, person: f.person.trim(), account: f.account };
  if (f.range === "dates") {
    out.from = dayMs(f.from, false);
    out.to = dayMs(f.to, true);
  } else if (f.range !== "all") out.from = Date.now() - Number(f.range) * DAY;
  return out;
}

export function Audit() {
  const [raw, setF] = useFilters(KEYS);
  const f: Filters = { ...raw, range: RANGES.some(([v]) => v === raw.range) ? raw.range : STANDARD };
  const over = useRef(false);
  const list = useList<Filters, AuditEntry>(async (p, before) => {
    const r = await adm().auditPage(request(p), PAGE, before);
    over.current = r.total_more === true;
    return { rows: r.entries, next_cursor: r.next_before, total: r.total ?? r.entries.length };
  }, f);
  const actions = useAsync(() => adm().auditActions(), []);
  const rows = list.rows && once(list.rows, (e) => e.id);
  const chosen = f.action.split(",").filter(Boolean);
  const filtered = f.q !== "" || chosen.length > 0 || f.person !== "" || f.account !== "" || f.range !== STANDARD;
  const clear = () => setF({ q: "", action: "", person: "", account: "", range: "", from: "", to: "" });
  const setRange = (range: string) => setF(range === "dates" ? { range } : { range: range === STANDARD ? "" : range, from: "", to: "" });
  const pick = (v: { person?: string; account?: string }) => setF({ person: v.person ?? "", account: v.account ?? "" });
  return (
    <>
      <PageHead title="Audit log" sub="Every admin action and approval of a computer, newest first.">
        <button class="btn" onClick={list.reload} disabled={list.loading}>
          {list.loading && <Spinner label="Loading" />} Refresh
        </button>
      </PageHead>
      <div class="filters">
        <SearchBox label="Search the log" value={f.q} onInput={(q) => setF({ q })} />
        <label>
          Person (part of an address)
          <input class="input" type="text" maxLength={100} autocomplete="off" spellcheck={false} value={f.person} onInput={(e) => setF({ person: (e.target as HTMLInputElement).value })} />
        </label>
        <label>
          Time
          <select class="input" value={f.range} onChange={(e) => setRange((e.target as HTMLSelectElement).value)}>
            {RANGES.map(([v, l]) => (
              <option key={v} value={v}>
                {l}
              </option>
            ))}
          </select>
        </label>
        {f.range === "dates" && (
          <>
            <label>
              From
              <input class="input" type="date" value={f.from} max={f.to || undefined} onInput={(e) => setF({ from: (e.target as HTMLInputElement).value })} />
            </label>
            <label>
              To
              <input class="input" type="date" value={f.to} min={f.from || undefined} onInput={(e) => setF({ to: (e.target as HTMLInputElement).value })} />
            </label>
          </>
        )}
      </div>
      <div class="filtermore">
        {actions.data && <ActionFilter list={actions.data} chosen={chosen} onChange={(a) => setF({ action: a.join(",") })} />}
        {actions.error && <ErrorBox error={actions.error} retry={actions.reload} what="The list of actions could not be loaded" />}
        <AccountFilter id={f.account} onPick={(account) => setF({ account })} />
      </div>
      <p class="row small" role="status">
        <span class="muted">Showing {RANGES.find(([v]) => v === f.range)![2]}.</span>
        {f.range !== "all" && (
          <button class="btn sm" onClick={() => setRange("all")}>
            Show all time
          </button>
        )}
        {filtered && (
          <button class="btn sm" onClick={clear}>
            Clear filters
          </button>
        )}
      </p>
      {list.error && <ErrorBox error={list.error} retry={list.reload} what="The log could not be loaded" />}
      {!rows && !list.error && <Loading what="Loading the log…" />}
      {rows && rows.length === 0 && !list.loading && !list.error && (
        <Empty title={filtered ? "No line matches" : "Nothing in the last 90 days"}>
          <p>{f.range === "all" ? "Remove a filter, or search for fewer words." : "Remove a filter, or look further back with Show all time."}</p>
        </Empty>
      )}
      {rows && rows.length > 0 && (
        <>
          <div class="card wide">
            <table class="t" aria-label="Audit log">
              <thead>
                <tr>
                  <th>Time</th>
                  <th class="col-mail">Who</th>
                  <th>What</th>
                  <th class="col-mail">About</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((e) => (
                  <Line key={e.id} e={e} pick={pick} />
                ))}
              </tbody>
            </table>
          </div>
          <ListFoot shown={rows.length} total={list.total} over={over.current} size={PAGE} busy={list.loading} onMore={list.next ? list.more : undefined} />
        </>
      )}
    </>
  );
}

function Name({ n, pick }: { n: Named; pick: (f: { person?: string; account?: string }) => void }) {
  if (!n.text) return <span class="muted">-</span>;
  const text = n.email ? <Email value={n.text} /> : n.text;
  return (
    <>
      {n.filter ? (
        <button type="button" class="linklike" title="Show only lines about this" onClick={() => pick(n.filter!)}>
          {text}
        </button>
      ) : (
        text
      )}
      {n.note && <span class="muted small"> ({n.note})</span>}
    </>
  );
}

function Line({ e, pick }: { e: AuditEntry; pick: (f: { person?: string; account?: string }) => void }) {
  const words = detailWords(e.action, e.detail);
  return (
    <tr>
      <td data-label="Time" class="nowrap">
        <time title={absTime(e.at)} dateTime={new Date(e.at).toISOString()}>
          {absTime(e.at).slice(0, 16)}
        </time>
      </td>
      <td data-label="Who">
        <Name n={who(e)} pick={pick} />
      </td>
      <td data-label="What">
        <strong>{e.label ?? e.action}</strong>
        {words && <div class="small wrapwords">{words}</div>}
        <details class="more">
          <summary>Details</summary>
          {/* other people's text: rendered as text only */}
          <pre class="rawdetail">{JSON.stringify({ time: absTime(e.at), who: e.actor_email, action: e.action, about: e.target, detail: e.detail }, null, 2)}</pre>
        </details>
      </td>
      <td data-label="About">
        <Name n={about(e)} pick={pick} />
      </td>
    </tr>
  );
}

/** Several actions, grouped by area; an area's own box chooses all of it. */
function ActionFilter({ list, chosen, onChange }: { list: AuditActions; chosen: string[]; onChange: (a: string[]) => void }) {
  const set = new Set(chosen);
  const change = (actions: string[], on: boolean) => {
    for (const a of actions) if (on) set.add(a);
    else set.delete(a);
    onChange([...set]);
  };
  const names = chosen.map((c) => list.actions.find((a) => a.action === c)?.label ?? c);
  return (
    <details class="actionfilter">
      <summary>
        Action: <strong>{chosen.length === 0 ? "All" : chosen.length === 1 ? names[0] : `${chosen.length} chosen`}</strong>
      </summary>
      <div class="actiongroups">
        {list.areas.map((area) => {
          const inArea = list.actions.filter((a) => a.area === area.id);
          const n = inArea.filter((a) => set.has(a.action)).length;
          return (
            <fieldset key={area.id}>
              <legend>
                <label>
                  <input type="checkbox" checked={n > 0 && n === inArea.length} ref={(el) => {
                    if (el) el.indeterminate = n > 0 && n < inArea.length;
                  }} onChange={(e) => change(inArea.map((a) => a.action), (e.target as HTMLInputElement).checked)} />
                  {area.label}
                </label>
              </legend>
              {inArea.map((a) => (
                <label key={a.action}>
                  <input type="checkbox" checked={set.has(a.action)} onChange={(e) => change([a.action], (e.target as HTMLInputElement).checked)} />
                  {a.label}
                </label>
              ))}
            </fieldset>
          );
        })}
      </div>
    </details>
  );
}

function AccountFilter({ id, onPick }: { id: string; onPick: (id: string) => void }) {
  const [open, setOpen] = useState(false);
  const acc = useAsync(async () => (id ? (await adm().account(id)).name : null), [id]);
  if (id)
    return (
      <p class="picked">
        <span>
          Account: <strong>{acc.data ?? (acc.loading ? "…" : "one that no longer exists")}</strong>
        </span>
        <button type="button" class="btn sm" onClick={() => onPick("")}>
          Any account
        </button>
      </p>
    );
  return (
    <details class="actionfilter" open={open} onToggle={(e) => setOpen((e.target as HTMLDetailsElement).open)}>
      <summary>
        Account: <strong>Any</strong>
      </summary>
      {open && <AccountPicker onPick={(a) => (setOpen(false), onPick(a.id))} />}
    </details>
  );
}
