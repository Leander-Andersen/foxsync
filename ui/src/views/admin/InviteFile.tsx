// Invitations from a file (DESIGN section 100): choose, preview, confirm, progress. The file is read here in the browser
// (csv.ts) and never uploaded; only the addresses and names go to the server, and nothing is stored before the last
// button.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import type { InvitePerson, InviteResult, InvitesPage } from "../../adminapi/invites";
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
  type Outcome,
  type Table,
  type Use,
} from "../../csv";
import { Email } from "../../email";
import { ListStep, MailWarning } from "./Invites";
import { guardLeave, remote } from "../../store";
import { Banner, Dialog, ErrorBox, PageHead, Spinner, useAction } from "../../ui";

const adm = () => remote().admin;
const CHECK_PER_CALL = 500;
const INVITE_PER_CALL = 100;
/** Rows of one group shown at first: a file may have 10,000. */
const SHOWN = 100;

interface Loaded {
  name: string;
  table: Table;
  columns: Columns;
  ask: boolean;
}

/**
 * A half-finished import is kept in this tab only (sessionStorage), so that a reload does not lose it. It is removed
 * when everybody is invited, and when the person says to leave it.
 */
const KEEP_FILE = "foxsync:invite-file";
const KEEP_TICKS = "foxsync:invite-ticks";
function kept<T>(key: string): T | null {
  try {
    return JSON.parse(sessionStorage.getItem(key) ?? "null") as T | null;
  } catch {
    return null;
  }
}
function keep(key: string, value: unknown) {
  try {
    if (value === null) sessionStorage.removeItem(key);
    else sessionStorage.setItem(key, JSON.stringify(value));
  } catch {
    /* no room, or storage is off: a reload then asks for the file again */
  }
}
const forget = () => (keep(KEEP_FILE, null), keep(KEEP_TICKS, null));
interface Ticks {
  /** the preview they belong to */
  of: string;
  use: Use;
  send: boolean;
  ticks: [number, boolean][];
}

export function InviteFile({ page, onClose }: { page: InvitesPage | null; onClose: () => void }) {
  const [file, setFile] = useState<Loaded | null>(() => kept<Loaded>(KEEP_FILE));
  const [problem, setProblem] = useState<string | null>(null);
  const [choosing, setChoosing] = useState(() => file?.ask ?? false);
  const [done, setDone] = useState(false);
  const adding = useRef(false);
  // where somebody wanted to go while the import was half finished
  const [leaving, setLeaving] = useState<string | null>(null);
  const unfinished = file !== null && !done;
  useEffect(() => {
    if (done) forget();
    else if (file) keep(KEEP_FILE, file);
  }, [file, done]);
  useEffect(() => {
    if (!unfinished) return;
    guardLeave((to) => (setLeaving(to), false));
    return () => guardLeave(null);
  }, [unfinished]);
  const open = async (input: HTMLInputElement) => {
    const f = input.files?.[0];
    if (!f) return;
    forget();
    setDone(false);
    setProblem(null);
    setFile(null);
    try {
      if (f.size > MAX_BYTES) throw new CsvError("too_large");
      const table = readTable(new Uint8Array(await f.arrayBuffer()));
      const found = findColumns(table.headers, table.rows);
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
        {page && <MailWarning page={page} />}
        <div class="card pad stack">
          <label class="field">
            {file ? "Choose another file" : "Choose a CSV file"}
            <input class="input" type="file" accept=".csv,.txt,text/csv,text/tab-separated-values" // emptied when it is opened again, not after reading: the field keeps showing the file's name
              onClick={(e) => ((e.target as HTMLInputElement).value = "")}
              onChange={(e) => open(e.target as HTMLInputElement)} />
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
        {file && !choosing && <Preview key={file.name + file.table.rows.length + JSON.stringify(file.columns)} file={file} page={page} onChange={() => setChoosing(true)} onClose={onClose} onAdding={(on) => (adding.current = on)} onDone={() => setDone(true)} />}
        {leaving !== null && (
          <Dialog
            title="Leave this import?"
            onClose={() => setLeaving(null)}
            footer={
              <>
                <button class="btn" onClick={() => setLeaving(null)}>
                  Stay
                </button>
                <button
                  class="btn primary"
                  onClick={() => {
                    guardLeave(null);
                    forget();
                    location.hash = leaving;
                  }}
                >
                  Leave
                </button>
              </>
            }
          >
            <p>{adding.current ? "Not everybody is added yet. Adding stops; those already added stay." : "Nobody from this file is invited yet. The file and your ticks are forgotten."}</p>
          </Dialog>
        )}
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

const person = (e: Entry): InvitePerson => ({ email: e.email!, alias: e.alias, name: e.name });

function Preview(p: { file: Loaded; page: InvitesPage | null; onChange: () => void; onClose: () => void; onAdding: (on: boolean) => void; onDone: () => void }) {
  const { file, page, onChange, onClose } = p;
  const of = JSON.stringify([file.name, file.table.rows.length, file.columns]);
  const [before] = useState(() => {
    const t = kept<Ticks>(KEEP_TICKS);
    return t?.of === of ? t : null;
  });
  const [use, setUse] = useState<Use>(before?.use ?? "both");
  // what the server says about each row, by line; null until asked
  const [outcomes, setOutcomes] = useState<Map<number, Outcome> | null>(null);
  // rows a person ticked or unticked, by line
  const [ticks, setTicks] = useState<Map<number, boolean>>(() => new Map(before?.ticks));
  const [search, setSearch] = useState("");
  const [send, setSend] = useState(before?.send ?? true);
  const [running, setRunning] = useState<{ done: number; of: number; results: Outcome[]; over: boolean } | null>(null);
  const check = useAction();
  const invite = useAction();
  const over = running?.over ?? false;
  useEffect(() => {
    if (!over) keep(KEEP_TICKS, { of, use, send, ticks: [...ticks] } satisfies Ticks);
  }, [use, send, ticks, over]);
  useEffect(() => {
    p.onAdding(running !== null && !over);
    if (over) p.onDone();
  }, [running, over]);
  const { entries, differing } = useMemo(() => readPeople(file.table, file.columns, use), [file, use]);

  const ask = () =>
    check.run(async () => {
      const rows = entries.filter((e) => e.email && !e.shared && !e.twice);
      const next = new Map<number, Outcome>();
      for (let i = 0; i < rows.length; i += CHECK_PER_CALL) {
        const part = rows.slice(i, i + CHECK_PER_CALL);
        const got = (await adm().invite(part.map(person), false, true)).results;
        part.forEach((e, n) => next.set(e.line, got[n]!));
      }
      setOutcomes(next);
    });
  useEffect(() => {
    setOutcomes(null);
    void ask();
  }, [use]);

  const groups = useMemo(() => {
    const out = new Map<GroupId, Entry[]>(GROUPS.map((g) => [g.id, []]));
    for (const e of entries) out.get(groupOf(e, outcomes?.get(e.line)))!.push(e);
    return out;
  }, [entries, outcomes]);
  const chosen = GROUPS.flatMap((g) => (g.ticked === null ? [] : groups.get(g.id)!.filter((e) => ticks.get(e.line) ?? g.ticked!)));
  const places = page?.list.configured && page.list.used !== null ? Math.max(page.list.max - page.list.used, 0) : null;
  const needed = chosen.reduce((n, e) => n + (e.alias ? 2 : 1), 0);

  const start = async (from: number, before: Outcome[]) => {
    // a ticked row of "refused before" is the confirmation the server asks for
    const people = chosen.map((e) => ({ ...person(e), invite_refused: outcomes?.get(e.line)?.result === "denied" }));
    const results = [...before];
    await invite.run(async () => {
      for (let i = from; i < people.length; i += INVITE_PER_CALL) {
        setRunning({ done: i, of: people.length, results: [...results], over: false });
        results.push(...(await adm().invite(people.slice(i, i + INVITE_PER_CALL), (page?.mail_ready ?? false) && send)).results);
      }
      setRunning({ done: people.length, of: people.length, results, over: true });
    });
  };

  // what a server without the Cloudflare connection leaves to do by hand
  const byHand = running && page && !page.list.configured ? chosen.slice(0, running.results.length).flatMap((e, i) => (running.results[i]!.result === "added" ? [e.email!, ...(e.alias ? [e.alias] : [])] : [])) : [];
  if (running) return <Progress byHand={byHand} running={running} busy={invite.busy} error={invite.error} mail={(page?.mail_ready ?? false) && send} onContinue={() => start(running.done, running.results)} onClose={onClose} />;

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
      {outcomes && !check.busy && !check.error && (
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
              return <GroupBox key={g.id} group={g} all={rows} rows={shown} ticks={ticks} setTicks={setTicks} outcomes={outcomes} searching={find !== ""} />;
            })}
          </ul>
          <WrongAddresses rows={groups.get("noaddress")!.filter((e) => e.raw)} />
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
  outcomes,
  searching,
}: {
  group: (typeof GROUPS)[number];
  all: Entry[];
  rows: Entry[];
  ticks: Map<number, boolean>;
  setTicks: (t: Map<number, boolean>) => void;
  outcomes: Map<number, Outcome>;
  searching: boolean;
}) {
  const [open, setOpen] = useState(group.open ?? false);
  const [more, setMore] = useState(SHOWN);
  const can = group.ticked !== null;
  const on = can ? all.filter((e) => ticks.get(e.line) ?? group.ticked!).length : 0;
  const set = (list: Entry[], value: boolean) => {
    const next = new Map(ticks);
    for (const e of list) next.set(e.line, value);
    setTicks(next);
  };
  const title = `${all.length.toLocaleString("en-US")} ${all.length === 1 ? (group.one ?? group.label) : group.label}`;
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
                  {outcomes.get(e.line)?.result === "denied" && " · was refused before"}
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
                <Reason entry={e} outcome={outcomes.get(e.line)} />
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

/** What was in the cell that is not an address, without opening the group: it is what has to be put right. */
function WrongAddresses({ rows }: { rows: Entry[] }) {
  const [more, setMore] = useState(5);
  if (!rows.length) return null;
  return (
    <div data-testid="wrong-addresses">
      <Banner level="warn" title={rows.length === 1 ? "1 address in the file is not right" : `${rows.length} addresses in the file are not right`}>
        {rows.slice(0, more).map((e) => (
          <p class="wrapany" key={e.line}>
            “{e.raw}” is not an email address. Correct row {e.line} in the file and choose it again.
          </p>
        ))}
        <p>The others can be invited now.</p>
        {rows.length > more && (
          <p>
            <button type="button" class="btn sm" onClick={() => setMore(more + SHOWN)}>
              Show {Math.min(SHOWN, rows.length - more)} more of {rows.length - more}
            </button>
          </p>
        )}
      </Banner>
    </div>
  );
}

/** Why a row that shares an address is not invited, and what to do about it. */
function Reason({ entry, outcome }: { entry: Entry; outcome: Outcome | undefined }) {
  if (entry.shared)
    return (
      <p class="small why">
        <span class="wrapany">{entry.shared.address}</span> is also in row {entry.shared.line}, and the two rows are not plainly the same person. Give each person an address of their own in the file, then choose it again.
      </p>
    );
  if (outcome?.result !== "conflict") return null;
  const other = outcome.with ?? "";
  return (
    <p class="small why">
      <Conflict outcome={outcome} /> Same person: add the other address to that account under{" "}
      <a href={`#/admin/accounts?q=${encodeURIComponent(other)}`}>Accounts</a>. Another person: correct the file.
    </p>
  );
}

/** Whose address it is, with a link to it. */
export function Conflict({ outcome }: { outcome: Outcome }) {
  const other = outcome.with ?? "";
  return outcome.account !== undefined ? (
    <span class="wrapany">
      An address is used by the account "{outcome.account}" (<a href={`#/admin/accounts?q=${encodeURIComponent(other)}`}>{other}</a>).
    </span>
  ) : (
    <span class="wrapany">
      An address belongs to somebody else who is invited (<a href={`#/admin/invites?q=${encodeURIComponent(other)}`}>{other}</a>).
    </span>
  );
}

function Progress({
  byHand,
  running,
  busy,
  error,
  mail,
  onContinue,
  onClose,
}: {
  byHand: string[];
  running: { done: number; of: number; results: Outcome[]; over: boolean };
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
          <ListStep addresses={byHand} />
          {other.length > 0 && (
            <ul class="addr-list">
              {count("has_account") > 0 && <li>{count("has_account")} already had an account</li>}
              {count("exists") > 0 && (
                <li>
                  {count("exists")} {count("exists") === 1 ? "was" : "were"} already invited
                </li>
              )}
              {count("denied") > 0 && <li>{count("denied")} not invited: refused before</li>}
              {count("conflict") > 0 && (
                <li>
                  {count("conflict")} not invited, as an address is somebody else's:{" "}
                  {other
                    .filter((x) => x.result === "conflict")
                    .slice(0, 20)
                    .map((x) => x.email)
                    .join(", ")}
                </li>
              )}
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
