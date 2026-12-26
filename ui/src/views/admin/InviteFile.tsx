// Invitations from a file (DESIGN section 100): choose, preview, confirm, progress. The file is read here in the browser
// (csv.ts) and never uploaded; only the addresses and names go to the server, and nothing is stored before the last
// button.
import { useEffect, useMemo, useState } from "preact/hooks";
import type { InviteResult, InvitesPage } from "../../adminapi/invites";
import {
  CsvError,
  GROUPS,
  MAX_BYTES,
  PROBLEM_TEXT,
  SEPARATOR_NAME,
  findColumns,
  groupOf,
  readPeople,
  readTable,
  type Columns,
  type Entry,
  type GroupId,
  type Status,
  type Table,
  type Use,
} from "../../csv";
import { Email } from "../../email";
import { remote } from "../../store";
import { Banner, ErrorBox, PageHead, Spinner, useAction } from "../../ui";

const adm = () => remote().admin;
const CHECK_PER_CALL = 200;
const INVITE_PER_CALL = 100;
/** Rows of one group shown at first: a file may have 10,000. */
const SHOWN = 100;

interface Loaded {
  name: string;
  table: Table;
  columns: Columns;
  ask: boolean;
}

export function InviteFile({ page, onClose }: { page: InvitesPage | null; onClose: () => void }) {
  const [file, setFile] = useState<Loaded | null>(null);
  const [problem, setProblem] = useState<string | null>(null);
  const [choosing, setChoosing] = useState(false);
  const open = async (input: HTMLInputElement) => {
    const f = input.files?.[0];
    input.value = "";
    if (!f) return;
    setProblem(null);
    setFile(null);
    try {
      if (f.size > MAX_BYTES) throw new CsvError("too_large");
      const table = readTable(new Uint8Array(await f.arrayBuffer()));
      const found = findColumns(table.headers);
      setFile({ name: f.name, table, ...found });
      setChoosing(found.ask);
    } catch (e) {
      setProblem(e instanceof CsvError ? e.message : PROBLEM_TEXT.not_text);
    }
  };
  return (
    <>
      <PageHead title="Invite from a file" crumbs={[{ label: "Invitations", href: "#/admin/invites" }, { label: "Invite from a file" }]}>
        <button type="button" class="btn" onClick={onClose}>
          Back to invitations
        </button>
      </PageHead>
      <div class="stack invites">
        <div class="card pad stack">
          <label class="field">
            {file ? "Choose another file" : "Choose a CSV file"}
            <input class="input" type="file" accept=".csv,.txt,text/csv,text/tab-separated-values" onChange={(e) => open(e.target as HTMLInputElement)} />
          </label>
          <p class="muted small">
            For example the user export from Microsoft Entra ("Download users"), or a spreadsheet saved as CSV with a column "email". The file stays in this browser.
          </p>
        </div>
        {problem && (
          <Banner level="bad" title="The file could not be read">
            {problem}
          </Banner>
        )}
        {file && choosing && (
          <ChooseColumns
            file={file}
            onDone={(columns) => {
              setFile({ ...file, columns, ask: false });
              setChoosing(false);
            }}
          />
        )}
        {file && !choosing && <Preview key={file.name + file.table.rows.length + JSON.stringify(file.columns)} file={file} page={page} onChange={() => setChoosing(true)} onClose={onClose} />}
      </div>
    </>
  );
}

function ChooseColumns({ file, onDone }: { file: Loaded; onDone: (c: Columns) => void }) {
  const [c, setC] = useState<Columns>(file.columns);
  const sample = file.table.rows[0]?.fields ?? [];
  const pick = (key: "email" | "login" | "name", label: string) => (
    <label class="field">
      {label}
      <select
        class="input"
        value={c[key] ?? ""}
        onChange={(e) => {
          const v = (e.target as HTMLSelectElement).value;
          setC({ ...c, [key]: v === "" ? null : Number(v) });
        }}
      >
        <option value="">None</option>
        {file.table.headers.map((h, i) => (
          <option key={i} value={i}>
            {h}
            {sample[i] ? ` (first row: ${sample[i]!.slice(0, 40)})` : ""}
          </option>
        ))}
      </select>
    </label>
  );
  return (
    <div class="card pad stack">
      <h2>Which columns?</h2>
      <p>{file.ask ? "The columns of this file could not be told apart for certain. Say which holds what." : "Change which column holds what."}</p>
      {pick("email", "Email address")}
      {pick("login", "Login name (used when there is no email address)")}
      {pick("name", "Name")}
      <div class="row">
        <button type="button" class="btn primary" disabled={c.email === null && c.login === null} onClick={() => onDone(c)}>
          Show the preview
        </button>
        {c.email === null && c.login === null && <span class="muted small">Choose the column with the addresses.</span>}
      </div>
    </div>
  );
}

function Preview({ file, page, onChange, onClose }: { file: Loaded; page: InvitesPage | null; onChange: () => void; onClose: () => void }) {
  const [use, setUse] = useState<Use>("both");
  const [status, setStatus] = useState<Map<string, Status>>(new Map());
  const [checked, setChecked] = useState(false);
  // rows a person ticked or unticked, by line
  const [ticks, setTicks] = useState<Map<number, boolean>>(new Map());
  const [search, setSearch] = useState("");
  const [send, setSend] = useState(true);
  const [running, setRunning] = useState<{ done: number; of: number; results: { email: string; result: InviteResult }[]; over: boolean } | null>(null);
  const check = useAction();
  const invite = useAction();
  const { entries, differing } = useMemo(() => readPeople(file.table, file.columns, use), [file, use]);

  const ask = () =>
    check.run(async () => {
      const addresses = [...new Set(entries.flatMap((e) => [e.email, e.alias]).filter((a): a is string => a !== null && !status.has(a)))];
      const next = new Map(status);
      for (let i = 0; i < addresses.length; i += CHECK_PER_CALL) {
        const got = await adm().inviteStatus(addresses.slice(i, i + CHECK_PER_CALL));
        for (const [a, s] of Object.entries(got)) next.set(a, s);
      }
      setStatus(next);
      setChecked(true);
    });
  useEffect(() => void ask(), [use]);

  const groups = useMemo(() => {
    const out = new Map<GroupId, Entry[]>(GROUPS.map((g) => [g.id, []]));
    for (const e of entries) out.get(groupOf(e, (a) => status.get(a)))!.push(e);
    return out;
  }, [entries, status]);
  const chosen = GROUPS.flatMap((g) => (g.ticked === null ? [] : groups.get(g.id)!.filter((e) => ticks.get(e.line) ?? g.ticked!)));
  const places = page?.list.configured && page.list.used !== null ? Math.max(page.list.max - page.list.used, 0) : null;
  const needed = chosen.reduce((n, e) => n + (e.alias ? 2 : 1), 0);

  const start = async (from: number, before: { email: string; result: InviteResult }[]) => {
    const people = chosen.map((e) => ({ email: e.email!, alias: e.alias, name: e.name }));
    const results = [...before];
    await invite.run(async () => {
      for (let i = from; i < people.length; i += INVITE_PER_CALL) {
        setRunning({ done: i, of: people.length, results: [...results], over: false });
        results.push(...(await adm().invite(people.slice(i, i + INVITE_PER_CALL), (page?.mail_ready ?? false) && send)).results);
      }
      setRunning({ done: people.length, of: people.length, results, over: true });
    });
  };

  if (running) return <Progress running={running} busy={invite.busy} error={invite.error} mail={(page?.mail_ready ?? false) && send} onContinue={() => start(running.done, running.results)} onClose={onClose} />;

  const email = file.columns.email !== null ? file.table.headers[file.columns.email] : null;
  const login = file.columns.login !== null ? file.table.headers[file.columns.login] : null;
  const find = search.trim().toLowerCase();
  const matches = (e: Entry) => !find || [e.email, e.alias, e.name, e.label].some((s) => s?.toLowerCase().includes(find));
  return (
    <>
      <div class="card pad stack">
        <p class="wrapany" data-testid="csv-summary">
          <strong>{file.name}</strong>: {file.table.rows.length.toLocaleString("en-US")} {file.table.rows.length === 1 ? "row" : "rows"}, separated by {SEPARATOR_NAME[file.table.separator]}, email from{" "}
          {email ? `"${email}"` : `"${login}"`}
          {email && login ? `, otherwise "${login}"` : ""}.
        </p>
        <div class="row">
          <button type="button" class="btn sm" onClick={onChange}>
            Change columns
          </button>
        </div>
        {differing > 0 && (
          <label class="field">
            {differing} {differing === 1 ? "row has" : "rows have"} a mail address and a login name that differ. Which may they sign in with?
            <select class="input" value={use} onChange={(e) => setUse((e.target as HTMLSelectElement).value as Use)}>
              <option value="both">Both (recommended; two places on the login list)</option>
              <option value="mail">The mail address</option>
              <option value="login">The login name</option>
            </select>
          </label>
        )}
      </div>
      {check.busy && <p role="status">Looking up who is known already…</p>}
      {check.error && <ErrorBox error={check.error} retry={ask} what="Could not look up who is known already" />}
      {checked && !check.busy && !check.error && (
        <>
          <label class="field">
            Search in the preview
            <input class="input" type="search" maxLength={100} value={search} onInput={(e) => setSearch((e.target as HTMLInputElement).value)} />
          </label>
          <ul class="groups">
            {GROUPS.map((g) => {
              const rows = groups.get(g.id)!;
              if (rows.length === 0) return null;
              const shown = rows.filter(matches);
              if (find && shown.length === 0) return null;
              return <GroupBox key={g.id} group={g} all={rows} rows={shown} ticks={ticks} setTicks={setTicks} status={status} searching={find !== ""} />;
            })}
          </ul>
          {find && entries.every((e) => !matches(e)) && <p class="muted">No row matches.</p>}
          {places !== null && needed > places && (
            <Banner level="warn" title="The login list has not enough places">
              This needs {needed} places, {places} are free. The people who do not fit are invited, but cannot sign in until there is room.
            </Banner>
          )}
          <div class="card pad stack">
            {page?.mail_ready ? (
              <label class="pickrow">
                <input type="checkbox" checked={send} onChange={(e) => setSend((e.target as HTMLInputElement).checked)} />
                Send the invitation mail
              </label>
            ) : (
              <p>No mail is sent: mail is not set up on this server.</p>
            )}
            <div class="row">
              <button type="button" class="btn primary" disabled={chosen.length === 0} onClick={() => start(0, [])}>
                Invite {chosen.length.toLocaleString("en-US")} {chosen.length === 1 ? "person" : "people"}
              </button>
              {chosen.length === 0 && <span class="muted small">Nobody is ticked.</span>}
            </div>
          </div>
        </>
      )}
    </>
  );
}

function GroupBox({
  group,
  all,
  rows,
  ticks,
  setTicks,
  status,
  searching,
}: {
  group: (typeof GROUPS)[number];
  all: Entry[];
  rows: Entry[];
  ticks: Map<number, boolean>;
  setTicks: (t: Map<number, boolean>) => void;
  status: Map<string, Status>;
  searching: boolean;
}) {
  const [open, setOpen] = useState(false);
  const [more, setMore] = useState(SHOWN);
  const can = group.ticked !== null;
  const on = can ? all.filter((e) => ticks.get(e.line) ?? group.ticked!).length : 0;
  const set = (list: Entry[], value: boolean) => {
    const next = new Map(ticks);
    for (const e of list) next.set(e.line, value);
    setTicks(next);
  };
  const title = `${all.length.toLocaleString("en-US")} ${group.label}`;
  return (
    <li class="card group" data-group={group.id}>
      <div class="group-head">
        {can ? (
          <label class="pickrow">
            <input
              type="checkbox"
              checked={on === all.length}
              ref={(el) => {
                if (el) el.indeterminate = on > 0 && on < all.length;
              }}
              onChange={(e) => set(all, (e.target as HTMLInputElement).checked)}
            />
            <strong>{title}</strong>
          </label>
        ) : (
          <strong class="group-title">{title}</strong>
        )}
        {group.note && <span class="muted small">{group.note}</span>}
        <button type="button" class="btn sm" aria-expanded={open || searching} onClick={() => setOpen(!open)}>
          {open || searching ? "Hide" : "Show"} <span class="sr">{title}</span>
        </button>
      </div>
      {(open || searching) && (
        <ul class="group-rows">
          {rows.slice(0, more).map((e) => {
            const body = (
              <>
                <span class="who">
                  {e.name && <span class="wrapany">{e.name}</span>}
                  {e.email ? <Email value={e.email} /> : !e.name && <span class="wrapany">{e.label || "empty row"}</span>}
                  {e.alias && (
                    <span class="muted small">
                      or <Email value={e.alias} />
                    </span>
                  )}
                </span>
                <span class="muted small">
                  row {e.line}
                  {e.check && " · please check the address: worked out from the login name"}
                  {e.email && status.get(e.email) === "signup_denied" && " · was refused before"}
                </span>
              </>
            );
            return (
              <li key={e.line}>
                {can ? (
                  <label class="pickrow">
                    <input type="checkbox" checked={ticks.get(e.line) ?? group.ticked!} onChange={(ev) => set([e], (ev.target as HTMLInputElement).checked)} />
                    {body}
                  </label>
                ) : (
                  <div class="pickrow">{body}</div>
                )}
              </li>
            );
          })}
          {rows.length > more && (
            <li>
              <button type="button" class="btn" onClick={() => setMore(more + SHOWN)}>
                Show {Math.min(SHOWN, rows.length - more)} more of {rows.length - more}
              </button>
            </li>
          )}
        </ul>
      )}
    </li>
  );
}

function Progress({
  running,
  busy,
  error,
  mail,
  onContinue,
  onClose,
}: {
  running: { done: number; of: number; results: { email: string; result: InviteResult }[]; over: boolean };
  busy: boolean;
  error: Error | null;
  mail: boolean;
  onContinue: () => void;
  onClose: () => void;
}) {
  const count = (r: InviteResult) => running.results.filter((x) => x.result === r).length;
  const added = count("added") + count("approved");
  const other = running.results.filter((x) => x.result !== "added" && x.result !== "approved");
  return (
    <div class="card pad stack">
      <h2 aria-live="polite">
        {running.over ? `${added} invited` : `Added ${running.done} of ${running.of}`}
        {busy && (
          <>
            {" "}
            <Spinner label="Inviting" />
          </>
        )}
      </h2>
      <progress max={running.of} value={running.done} aria-label="People added" />
      {!running.over && !error && <p>Keep this page open until everybody is added.</p>}
      {error && (
        <>
          <ErrorBox error={error} what="Adding stopped" />
          <p>Those already added stay. Continuing is safe: nobody is added twice.</p>
          <button type="button" class="btn primary" disabled={busy} onClick={onContinue}>
            Continue
          </button>
        </>
      )}
      {running.over && (
        <>
          <p>{mail ? "The mails are sent from the list of invitations. You can close the page at any time: the server continues." : "No mail is sent. Tell people the address of this page."}</p>
          {other.length > 0 && (
            <ul class="addr-list">
              {count("has_account") > 0 && <li>{count("has_account")} already had an account</li>}
              {count("exists") > 0 && <li>{count("exists")} were already invited</li>}
              {count("invalid") > 0 && (
                <li>
                  {count("invalid")} could not be used:{" "}
                  {other
                    .filter((x) => x.result === "invalid")
                    .slice(0, 20)
                    .map((x) => x.email)
                    .join(", ")}
                </li>
              )}
            </ul>
          )}
          <button type="button" class="btn primary" onClick={onClose}>
            Back to invitations
          </button>
        </>
      )}
    </div>
  );
}
