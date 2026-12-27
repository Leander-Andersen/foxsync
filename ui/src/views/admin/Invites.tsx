// Admin, Invitations (DESIGN section 100): the list, one person, a file of people, and the Cloudflare login list.
import { useEffect, useRef, useState } from "preact/hooks";
import type { InviteRow, InvitesPage, ListCheck } from "../../adminapi/invites";
import type { Outcome } from "../../csv";
import { Email } from "../../email";
import { clockTime } from "../../format";
import { ListFoot, SearchBox, useList } from "../../list";
import { go, remote, setQuery, toast } from "../../store";
import { Banner, CopyButton, Empty, ErrorBox, HoldButton, Loading, PageHead, Pill, Spinner, Time, useAction } from "../../ui";
import { Conflict, InviteFile } from "./InviteFile";
import { ListConnection } from "./ListConnect";

const adm = () => remote().admin;
const site = () => location.origin + "/app/";

const STATE: Record<InviteRow["state"], [string, "ok" | "warn" | "bad" | "info" | "neutral"]> = {
  waiting: ["Waiting to send", "info"],
  sent: ["Mail sent, not yet used", "info"],
  no_mail: ["No mail sent", "warn"],
  failed: ["Mail failed", "bad"],
  used: ["Has an account", "ok"],
  withdrawn: ["Withdrawn", "neutral"],
  expired: ["Expired", "neutral"],
};

const MAIL_ERRORS: Record<string, string> = {
  dns: "the mail server's name was not found",
  refused: "the mail server did not accept the connection",
  timeout: "the mail server did not answer in time",
  tls: "the encrypted connection to the mail server failed",
  no_starttls: "the mail server offers no encryption",
  login: "the mail server refused the user name or password",
  sender_refused: "the mail server refused the sender address",
  recipient_refused: "the mail server refused the address",
  protocol: "the mail server's answer was not understood",
  limit: "a limit of the mail account is reached",
  interrupted: "sending was interrupted",
  list_refused: "Cloudflare refused the address for the login list",
  not_configured: "mail is not set up",
  no_settings_key: "this server has no SETTINGS_KEY",
  invalid_settings_key: "the server's SETTINGS_KEY is not usable",
  settings_key_changed: "the mail password has to be typed again",
  invalid_box: "the mail password has to be typed again",
};
/** where the words differ when mail goes through smtp2go's API */
const API_ERRORS: Record<string, string> = {
  refused: "smtp2go could not be reached",
  timeout: "smtp2go did not answer in time",
  login: "smtp2go refused the API key",
  sender_refused: "smtp2go refused the sender address",
  recipient_refused: "smtp2go did not take the mail for this address",
  limit: "a limit at smtp2go is reached",
  protocol: "smtp2go's answer was not understood",
  settings_key_changed: "the API key has to be typed again",
  invalid_box: "the API key has to be typed again",
};
/** "login:535" -> "the mail server refused the user name or password (535)" */
const mailError = (s: string, method?: "smtp" | "api") => {
  const [kind, code] = s.split(":");
  return ((method === "api" ? API_ERRORS[kind!] : undefined) ?? MAIL_ERRORS[kind!] ?? kind!) + (code ? ` (${code})` : "");
};

const LIST_ERRORS: Record<string, string> = {
  token_refused: "Cloudflare refused the token. Make a new one and store it in the Worker as CF_LIST_TOKEN.",
  list_not_found: "Cloudflare does not know the list. Check CF_ACCOUNT_ID and CF_LIST_ID in the Worker.",
  rate_limited: "Cloudflare asks to wait. The server tries again by itself.",
  unreachable: "Cloudflare could not be reached. The server tries again by itself.",
  refused: "Cloudflare refused every address. Check in the Cloudflare dashboard that the list is of the type User email.",
  bad_answer: "Cloudflare's answer was not a complete list, so nothing was changed. The server tries again by itself.",
  list_full: "The login list is full. Press Check now and remove entries you no longer need.",
};
/** where the words differ when the list was connected on this page */
const PAGE_ERRORS: Record<string, string> = {
  token_refused: "Cloudflare refused the token: it may have expired or been removed. Make a new one and press Change below.",
  list_not_found: "The list is gone at Cloudflare. Press Change below and choose another, or make a new one.",
};

/** As the start of a sentence. */
const sentence = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

const limit = 50;

export function Invites({ sub }: { sub?: string }) {
  const query = new URLSearchParams(location.hash.split("?")[1] ?? "");
  const [q, setQ] = useState(query.get("q") ?? "");
  const [state, setState] = useState(query.get("state") ?? "");
  // each view has its own address, so the menu, the path above the title and Back all work
  const view = sub === "new" ? "one" : sub === "file" ? "file" : "list";
  const [top, setTop] = useState<InvitesPage | null>(null);
  const list = useList<{ q: string; state: string }, InviteRow>(
    async (p, cursor) => {
      const page = await adm().invitesPage({ q: p.q.trim(), state: p.state, limit, cursor });
      setTop(page);
      return { rows: page.invites, next_cursor: page.next_cursor, total: page.total };
    },
    { q, state },
  );
  useEffect(() => setQuery({ q: q.trim(), state }), [q, state]);
  const act = useAction();
  const done = async (fn: () => Promise<unknown>, said: string) => {
    if (await act.run(async () => (await fn(), true))) toast(said);
    list.reload();
  };

  // While something waits and the page is open, it asks the server to go on; the server also does so by itself.
  const busy = top !== null && ((top.waiting > 0 && top.mail_ready && !top.mail_stopped && !top.mail_held) || (top.list.configured && !top.list.last_error && top.list.pending + top.list.removals > 0));
  const [driveError, setDriveError] = useState<Error | null>(null);
  const reload = useRef(list.reload);
  reload.current = list.reload;
  useEffect(() => {
    if (!busy || view === "file") return;
    let off = false;
    let timer: number | undefined;
    const step = async () => {
      try {
        const r = await adm().inviteRun();
        if (off) return;
        setDriveError(null);
        reload.current();
        const at = Math.min(...[r.next_at, r.list.next_at].filter((x): x is number => x !== null), Date.now() + 60_000);
        timer = window.setTimeout(step, Math.max(at - Date.now(), 2000));
      } catch (e) {
        if (off) return;
        setDriveError(e as Error);
        timer = window.setTimeout(step, 30_000);
      }
    };
    timer = window.setTimeout(step, 300);
    return () => {
      off = true;
      window.clearTimeout(timer);
    };
  }, [busy, view]);

  const resendFailed = () =>
    act.run(async () => {
      const { queued } = await adm().inviteResendFailed();
      toast(`${queued} ${queued === 1 ? "mail" : "mails"} will be sent again.`);
      list.reload();
    });

  const filtered = q.trim() !== "" || state !== "";
  const back = () => go("/admin/invites");
  // whatever was done on the other view is in the list
  useEffect(() => {
    if (view === "list") list.reload();
  }, [view]);
  if (view === "file") return <InviteFile page={top} onClose={back} />;
  return (
    <>
      <PageHead title="Invitations" sub="An invited person gets an account at their first sign-in, without waiting for approval.">
        <button type="button" class="btn primary" onClick={() => go("/admin/invites/new")} aria-expanded={view === "one"}>
          Invite one person
        </button>
        <button type="button" class="btn" onClick={() => go("/admin/invites/file")}>
          Invite from a file
        </button>
      </PageHead>
      <div class="stack invites">
        {top && <MailWarning page={top} />}
        {view === "one" && <InviteOne page={top} onClose={back} onInvited={list.reload} />}
        {top && <Notices page={top} onRetry={() => done(() => adm().inviteRetry(), "Trying again.")} />}
        {top && busy && (
          <Banner level="info" title={top.waiting > 0 ? `${top.waiting} ${top.waiting === 1 ? "mail waits" : "mails wait"} to be sent` : "The login list is being updated"}>
            {top.list.pending > 0 && <>{top.list.pending} still to be added to the login list. </>}
            You can close this page. The server continues.
          </Banner>
        )}
        {top && <Unmailed page={top} state={state} onShow={() => (setQ(""), setState("unmailed"))} />}
        {top && top.failed > 0 && (
          <div class="row">
            {top.failed} {top.failed === 1 ? "mail" : "mails"} could not be sent.
            {top.mail_ready && top.failed_again > 0 && (
              <button type="button" class="btn sm" disabled={act.busy} onClick={resendFailed}>
                Send all failed again
              </button>
            )}
          </div>
        )}
        {driveError && <ErrorBox error={driveError} what="The server could not go on just now" />}
        {act.error && <ErrorBox error={act.error} />}
        {top && <LoginList page={top} onChanged={list.reload} />}

        {(filtered || (top?.total ?? 0) > 0) && (
          <div class="invite-filters">
            <SearchBox label="Search" placeholder="Name or email address" value={q} onInput={setQ} />
            <label class="field">
              State
              <select class="input" value={state} onChange={(e) => setState((e.target as HTMLSelectElement).value)}>
                <option value="">All</option>
                <option value="unmailed">Has not got the mail</option>
                {Object.entries(STATE).map(([k, [label]]) => (
                  <option key={k} value={k}>
                    {label}
                  </option>
                ))}
              </select>
            </label>
          </div>
        )}
        {list.error && <ErrorBox error={list.error} retry={list.reload} />}
        {!list.rows && !list.error && <Loading what="Loading invitations…" />}
        {list.rows && list.rows.length === 0 && (
          <Empty title={filtered ? "No invitation matches" : "No invitations yet"}>
            <p>{filtered ? "Change the search or the state above." : "Invite one person, or choose a file with the people to invite."}</p>
          </Empty>
        )}
        {list.rows && list.rows.length > 0 && (
          <>
            <div class="card scroll-x">
              <table class="t stackable" aria-label="Invitations">
                <thead>
                  <tr>
                    <th class="col-mail">Email address</th>
                    <th>Name</th>
                    <th>State</th>
                    <th>Invited</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {list.rows.map((i) => (
                    <Row key={i.email} i={i} mailReady={top?.mail_ready ?? false} onResend={() => done(() => adm().inviteResend(i.email), "The mail will be sent.")} onWithdraw={() => done(() => adm().inviteWithdraw(i.email), "Invitation withdrawn.")} />
                  ))}
                </tbody>
              </table>
            </div>
            <ListFoot shown={list.rows.length} total={list.total} onMore={list.more} busy={list.loading} size={limit} />
          </>
        )}
      </div>
    </>
  );
}

function Row({ i, mailReady, onResend, onWithdraw }: { i: InviteRow; mailReady: boolean; onResend: () => void; onWithdraw: () => void }) {
  const [label, level] = STATE[i.state];
  const open = i.state !== "used" && i.state !== "withdrawn";
  const resend = i.state === "failed" ? "Try again" : i.state === "no_mail" ? "Send mail" : i.state === "waiting" ? null : "Send again";
  return (
    <tr data-testid="invite-row">
      <td data-label="Email address">
        <Email value={i.email} />
        {i.alias && (
          <div class="muted small">
            or <Email value={i.alias} />
          </div>
        )}
      </td>
      <td data-label="Name">{i.name ?? <span class="muted">none</span>}</td>
      <td data-label="State">
        <Pill level={level}>{label}</Pill>
        {i.state === "failed" && i.mail_error && <div class="small">{mailError(i.mail_error)}</div>}
        {i.list_pending && open && <div class="small muted">Not on the login list yet</div>}
        {i.list_refused && open && i.mail_error !== "list_refused" && (
          <div class="small">
            Cloudflare refused <span class="wrapany">{i.list_refused}</span> for the login list
          </div>
        )}
      </td>
      <td data-label="Invited">
        <Time ms={i.created_at} />
      </td>
      <td class="act-cell">
        {open && (
          <div class="row">
            {mailReady && resend && (
              <button type="button" class="btn sm" onClick={onResend} aria-label={`${resend}: ${i.email}`}>
                {resend}
              </button>
            )}
            <HoldButton label="Hold to withdraw" class="sm" title={`Hold for 3 seconds to withdraw the invitation of ${i.email}`} onDone={onWithdraw} />
          </div>
        )}
        {i.state === "withdrawn" && <span class="small muted">Invite again to renew</span>}
        {i.state === "used" && (
          <a class="small" href={`#/admin/accounts?q=${encodeURIComponent(i.email)}`}>
            Show account
          </a>
        )}
      </td>
    </tr>
  );
}

/** Who has not got the mail, in one line, with the way to see them and to copy their addresses. */
function Unmailed({ page, state, onShow }: { page: InvitesPage; state: string; onShow: () => void }) {
  const [addresses, setAddresses] = useState<string | null>(null);
  const a = useAction();
  const c = page.mail_counts;
  const without = c ? c.failed + c.unsent : 0;
  // what was fetched is of the moment it was asked for
  useEffect(() => setAddresses(null), [without]);
  if (!c || !without) return null;
  const fetchAll = () =>
    a.run(async () => {
      const all: string[] = [];
      let cursor: string | null = null;
      do {
        const p: InvitesPage = await adm().invitesPage({ q: "", state: "unmailed", limit: 200, cursor });
        all.push(...p.invites.map((i) => i.email));
        cursor = p.next_cursor;
      } while (cursor);
      const text = all.join("\n");
      setAddresses(text);
      // the button under the box copies too, where the browser refuses it here
      await navigator.clipboard.writeText(text).then(
        () => toast(`${all.length} ${all.length === 1 ? "address" : "addresses"} copied.`),
        () => {},
      );
    });
  return (
    <div class="stack" data-testid="unmailed">
      <div class="row">
        <span>
          {c.sent + without} invited: {c.sent} sent, {c.failed} failed, {c.unsent} not sent.
        </span>
        {state !== "unmailed" && (
          <button type="button" class="btn sm" onClick={onShow}>
            Show the {without} without mail
          </button>
        )}
        <button type="button" class="btn sm" disabled={a.busy} onClick={fetchAll}>
          {a.busy && <Spinner />} Copy their addresses
        </button>
      </div>
      {a.error && <ErrorBox error={a.error} what="Could not collect the addresses" />}
      {addresses !== null && (
        <>
          <textarea class="input mono addresses" readOnly rows={Math.min(without, 6)} value={addresses} aria-label="Addresses without mail" />
          <div>
            <CopyButton text={addresses} label="Copy addresses" />
          </div>
        </>
      )}
    </div>
  );
}

/** Before anybody is invited: mail that is known not to work, or not known to. */
export function MailWarning({ page }: { page: InvitesPage }) {
  if (!page.mail_ready || page.mail_stopped) return null;
  if (page.mail_test === "failed")
    return (
      <Banner level="warn" title="The last test mail failed, so invitations will probably not arrive.">
        <a class="btn sm" href="#/admin/mail">
          Put mail right
        </a>
      </Banner>
    );
  if (page.mail_test === "never")
    return (
      <Banner level="warn" title="Mail has not been tested yet.">
        <a class="btn sm" href="#/admin/mail">
          Send a test mail
        </a>
      </Banner>
    );
  return null;
}

/** What stands in the way of mail or the login list, each with what to do. */
function Notices({ page, onRetry }: { page: InvitesPage; onRetry: () => void }) {
  return (
    <>
      {page.mail_stopped && (
        <Banner level="bad" title="Sending mail has stopped">
          {sentence(mailError(page.mail_stopped, page.mail_method))}. Nothing more is tried, so the mail account does not get locked. Correct it under <a href="#/admin/mail">Mail</a>, then{" "}
          <button type="button" class="btn sm" onClick={onRetry}>
            Try again
          </button>
        </Banner>
      )}
      {page.mail_ready && !page.mail_stopped && page.mail_held && (
        <Banner level="warn" title={page.mail_method === "api" ? "Mail waits: smtp2go is not taking it" : "The mail server cannot be reached"}>
          {sentence(mailError(page.mail_held.error, page.mail_method))}. No mail is lost: the server tries again at {clockTime(page.mail_held.until)}. Check the settings under <a href="#/admin/mail">Mail</a>, or{" "}
          <button type="button" class="btn sm" onClick={onRetry}>
            Try now
          </button>
        </Banner>
      )}
      {!page.mail_ready && (
        <Banner level="info" title="No mail is sent">
          Mail is not set up on this server. Tell people the address of this page yourself: <strong class="wrapany">{site()}</strong> <CopyButton text={site()} what="address" /> Or set it up under{" "}
          <a href="#/admin/mail">Mail</a>.
        </Banner>
      )}
      {page.list.last_error && (
        <Banner level="bad" title="The login list was not updated">
          {(page.list.source === "page" ? PAGE_ERRORS[page.list.last_error] : undefined) ?? LIST_ERRORS[page.list.last_error] ?? page.list.last_error}{" "}
          {page.list.pending > 0 && (
            <>
              {page.list.pending === 1 ? "1 invitation waits; its mail is held until it is" : `${page.list.pending} invitations wait; their mail is held until they are`} on the list.{" "}
            </>
          )}
          <button type="button" class="btn sm" onClick={onRetry}>
            Try again
          </button>
        </Banner>
      )}
    </>
  );
}

const LOGIN_LIST = "https://one.dash.cloudflare.com/";

/** Without the Cloudflare connection an invited person is turned away until the address is put on the list by hand. */
export function ListStep({ addresses }: { addresses: string[] }) {
  if (!addresses.length) return null;
  const n = addresses.length;
  return (
    <div data-testid="list-step">
      <Banner level="warn" title="One more step">
        <p class="wrapany">
          Add {n === 1 ? "this address" : `these ${n} addresses`} to the login list at Cloudflare, or {n === 1 ? "the person is" : "the people are"} turned away.{n === 1 && <> ({addresses[0]})</>}
        </p>
        <p class="row">
          <CopyButton text={addresses.join("\n")} label={n === 1 ? "Copy the address" : `Copy the ${n} new addresses`} />
          <a class="btn sm" href={LOGIN_LIST} target="_blank" rel="noopener">
            Open Cloudflare
          </a>
        </p>
      </Banner>
    </div>
  );
}

/** The Cloudflare login list: how full it is, who is missing on it, and what is on it that foxsync does not know. */
function LoginList({ page, onChanged }: { page: InvitesPage; onChanged: () => void }) {
  const [check, setCheck] = useState<ListCheck | null>(null);
  const [chosen, setChosen] = useState<Set<string>>(new Set());
  const a = useAction();
  const run = () =>
    a.run(async () => {
      try {
        setCheck(await adm().listCheck());
        setChosen(new Set());
      } finally {
        // a refused token or a list that is gone is part of the page's state too
        onChanged();
      }
    });
  const change = async (fn: () => Promise<string>) => {
    await a.run(async () => {
      toast(await fn());
      setCheck(await adm().listCheck());
      setChosen(new Set());
      onChanged();
    });
  };
  const l = page.list;
  const add = async () => {
    let n = 0;
    const refused: string[] = [];
    for (let i = 0; i < check!.missing.length; i += 50) {
      const r = await adm().listAdd(check!.missing.slice(i, i + 50));
      n += r.added;
      refused.push(...r.refused);
    }
    return `${n} added to the login list.` + (refused.length ? ` Cloudflare refused ${refused.slice(0, 5).join(", ")}.` : "");
  };
  return (
    <section class="card pad stack" aria-label="Who may open the sign-in page">
      <h2>Who may open the sign-in page</h2>
      {l.configured ? (
        <p>
          {l.source === "page" && l.name && <span class="wrapany">Connected to the list {l.name}. </span>}
          {l.used === null ? "Not checked yet. " : `${l.used} of ${l.max.toLocaleString("en-US")} places used. `}
          {l.missing !== null && l.missing > 0 && `${l.missing} who should be on it ${l.missing === 1 ? "is" : "are"} not. `}
          {l.checked_at !== null && (
            <span class="muted small">
              Checked <Time ms={l.checked_at} />.
            </span>
          )}
        </p>
      ) : (
        <p>This server cannot add people to the Cloudflare login list. Add their addresses there yourself.</p>
      )}
      {l.refused_removals?.length > 0 && (
        <p class="wrapany">
          Cloudflare would not take {l.refused_removals.join(", ")} off the list. Remove {l.refused_removals.length === 1 ? "it" : "them"} in the{" "}
          <a href="https://one.dash.cloudflare.com/" target="_blank" rel="noopener">
            Cloudflare dashboard
          </a>
          , under Lists.
        </p>
      )}
      <div class="row">
        <button type="button" class="btn" onClick={run} disabled={a.busy}>
          {a.busy && <Spinner label="Checking" />} {l.configured ? "Check now" : "Show the addresses"}
        </button>
        {check && (
          <button type="button" class="btn" onClick={() => setCheck(null)}>
            Close
          </button>
        )}
      </div>
      {a.error && <ErrorBox error={a.error} />}
      <ListConnection
        list={l}
        onConnected={run}
        onChanged={() => {
          // what was found on the list before says nothing now
          setCheck(null);
          onChanged();
        }}
      />
      {check && !check.configured && (
        <>
          <p>
            {check.missing.length} {check.missing.length === 1 ? "address belongs" : "addresses belong"} on the list: everybody with an account, every administrator and every open invitation.
          </p>
          <textarea class="input mono addresses" readOnly rows={Math.min(check.missing.length, 8)} value={check.missing.join("\n")} aria-label="Addresses for the login list" />
          <CopyButton text={check.missing.join("\n")} label="Copy addresses" size="" />
        </>
      )}
      {check && check.configured && (
        <>
          {check.missing.length === 0 ? (
            <p role="status">Nobody is missing.</p>
          ) : (
            <div class="stack">
              <h3>{check.missing.length} missing on the list</h3>
              <ul class="addr-list">
                {check.missing.slice(0, 100).map((e) => (
                  <li key={e}>
                    <Email value={e} />
                  </li>
                ))}
              </ul>
              {check.missing.length > 100 && <p class="muted small">and {check.missing.length - 100} more</p>}
              <button type="button" class="btn primary" disabled={a.busy} onClick={() => change(add)}>
                Add {check.missing.length} to the list
              </button>
            </div>
          )}
          {check.extra.length > 0 && (
            <div class="stack">
              <h3>{check.extra.length} on the list that foxsync does not know</h3>
              <p class="small">They may be there for another site. Tick only the ones that should no longer get to the sign-in of anything that uses this list.</p>
              <ul class="addr-list">
                {check.extra.slice(0, 100).map((x) => (
                  <li key={x.email}>
                    <label class="pickrow">
                      <input
                        type="checkbox"
                        checked={chosen.has(x.email)}
                        onChange={(ev) => {
                          const next = new Set(chosen);
                          if ((ev.target as HTMLInputElement).checked) next.add(x.email);
                          else next.delete(x.email);
                          setChosen(next);
                        }}
                      />
                      <Email value={x.email} />
                      {x.asking && <span class="muted small">has asked for access</span>}
                    </label>
                  </li>
                ))}
              </ul>
              {check.extra.length > 100 && <p class="muted small">and {check.extra.length - 100} more (after these are removed)</p>}
              {chosen.size > 0 && (
                <HoldButton
                  key={[...chosen].join()}
                  label={`Hold to remove ${chosen.size} from the login list`}
                  busyLabel="Removing…"
                  onDone={() => change(async () => `${(await adm().listRemove([...chosen].slice(0, 100))).removed} removed from the login list.`)}
                />
              )}
              <p class="muted small">Somebody who is signed in stays signed in to the site until that sign-in ends.</p>
            </div>
          )}
        </>
      )}
    </section>
  );
}

function InviteOne({ page, onClose, onInvited }: { page: InvitesPage | null; onClose: () => void; onInvited: () => void }) {
  const mailReady = page?.mail_ready ?? false;
  // the address whose mail is on its way: its line in the list says what became of it
  const [follow, setFollow] = useState<string | null>(null);
  // the address just invited, for the step that a server without the Cloudflare connection leaves to the administrator
  const [added, setAdded] = useState("");
  const [email, setEmail] = useState("");
  const [name, setName] = useState("");
  const [send, setSend] = useState(true);
  const [said, setSaid] = useState<{ level: "ok" | "warn"; text: string; conflict?: Outcome } | null>(null);
  const a = useAction();
  const first = useRef<HTMLInputElement>(null);
  useEffect(() => first.current?.focus(), []);
  // an address whose request was refused: invited only after being asked about it
  const [refused, setRefused] = useState<string | null>(null);
  useEffect(() => {
    if (!follow) return;
    let off = false;
    adm()
      .invitesPage({ q: follow, state: "", limit: 5, cursor: null })
      .then((p) => {
        const row = p.invites.find((i) => i.email === follow);
        if (off || (row?.state !== "sent" && row?.state !== "failed")) return;
        setSaid(row.state === "sent" ? { level: "ok", text: `${follow} is invited. Mail sent.` } : { level: "warn", text: `${follow} is invited. Mail failed: ${mailError(row.mail_error ?? "protocol")}.` });
        setFollow(null);
      })
      .catch(() => {});
    return () => {
      off = true;
    };
  }, [follow, page]);
  const submit = async (e: Event) => {
    e.preventDefault();
    await invite(false);
  };
  const invite = async (anyway: boolean) => {
    setSaid(null);
    setRefused(null);
    setFollow(null);
    setAdded("");
    const address = email.trim();
    await a.run(async () => {
      const r = (await adm().invite([{ email: address, name: name.trim(), invite_refused: anyway }], mailReady && send)).results[0]!;
      if (r.result === "denied") return setRefused(r.denied ?? r.email);
      const after = r.mail_after ? ` A mail went to that address less than an hour ago, so this one is sent after ${clockTime(r.mail_after)}.` : " The mail is waiting to be sent.";
      const text = {
        added: mailReady && send ? `${r.email} is invited.${after}` : `${r.email} is invited. No mail is sent: tell them to open ${site()} and sign in with that address.`,
        approved: `${r.email} had asked for access and has an account now.`,
        exists: `${r.email} is already invited. Use Send again in the list.`,
        has_account: `${r.email} already has an account.`,
        invalid: "That is not an address that can be used.",
        conflict: "",
      }[r.result];
      const good = r.result === "added" || r.result === "approved";
      setSaid({ level: good ? "ok" : "warn", text, conflict: r.result === "conflict" ? r : undefined });
      if (r.result === "added") setAdded(r.email);
      if (r.result === "added" && mailReady && send && !r.mail_after) setFollow(r.email);
      if (good) {
        setEmail("");
        setName("");
        first.current?.focus();
      }
      onInvited();
    });
  };
  return (
    <form class="card pad stack invite-one" onSubmit={submit} aria-label="Invite one person">
      <h2>Invite one person</h2>
      <label class="field">
        Email address
        <input ref={first} class="input" type="email" required maxLength={254} autocomplete="off" spellcheck={false} value={email} onInput={(e) => {
            setEmail((e.target as HTMLInputElement).value);
            setRefused(null);
          }} />
      </label>
      <label class="field">
        Name (may be left empty)
        <input class="input" maxLength={64} autocomplete="off" value={name} onInput={(e) => setName((e.target as HTMLInputElement).value)} />
      </label>
      {mailReady && (
        <label class="pickrow">
          <input type="checkbox" checked={send} onChange={(e) => setSend((e.target as HTMLInputElement).checked)} />
          Send the invitation mail
        </label>
      )}
      <div class="row">
        <button type="submit" class="btn primary" disabled={a.busy}>
          {a.busy && <Spinner />} Invite
        </button>
        <button type="button" class="btn" onClick={onClose}>
          Close
        </button>
      </div>
      {said && (
        <Banner level={said.level} title={said.level === "ok" ? "Done" : said.text.includes(" is invited.") ? "Invited, but the mail did not go" : "Nothing was changed"}>
          {said.conflict ? (
            <>
              <Conflict outcome={said.conflict} /> If it is the same person, add the address to that account under <a href="#/admin/accounts">Accounts</a>.
            </>
          ) : (
            <span class="wrapany">{said.text}</span>
          )}
        </Banner>
      )}
      {added && page && !page.list.configured && <ListStep addresses={[added]} />}
      {refused && (
        <Banner level="warn" title="This person was refused before">
          <p class="wrapany">A request for access from {refused} was refused. Nothing was changed. Invite only if they should get an account after all.</p>
          <HoldButton label="Hold to invite anyway" class="sm" onDone={() => invite(true)} />
        </Banner>
      )}
      {a.error && <ErrorBox error={a.error} what="Could not invite" />}
    </form>
  );
}
