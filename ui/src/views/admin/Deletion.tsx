/** Deleting an account (0.13, DESIGN section 95): the part on the account page, the progress and the list. */
import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import type { Deletion, DeletionPreview, DeletionStep, Refusal } from "../../adminapi/deletion";
import { ApiError } from "../../backend";
import { Email } from "../../email";
import { friendlyError } from "../../errors";
import { bytes, plural } from "../../format";
import { go, remote, useAsync } from "../../store";
import { Banner, CopyButton, Empty, ErrorBox, HoldButton, IconCheck, Loading, PageHead, Pill, Spinner, Time } from "../../ui";

const adm = () => remote().admin;
const n = (v: number) => v.toLocaleString("en-GB");

/**
 * The addresses of the accounts deleted in this tab, for the list the administrator may keep by hand. Only in memory: the
 * server forgets them, and so does a reload.
 */
const deletedHere = new Map<string, string[]>();
/** What has to be removed at Cloudflare from a list that is not connected any more: said by the server once. */
const byHand = new Map<string, { list_name: string | null; addresses: string[] }[]>();

const REFUSED: Record<Refusal, { why: string; instead: preact.ComponentChildren }> = {
  own_account: {
    why: "This is your own account, or it had your address before.",
    instead: "Ask another administrator to delete it. To only stop syncing, remove your computers under Computers.",
  },
  bootstrap_admin: {
    why: "One of its addresses is an administrator set in the server's configuration.",
    instead: "Take the address out of BOOTSTRAP_ADMINS and deploy the server, or remove it from this account under Email addresses above.",
  },
  last_admin: {
    why: "No other administrator would be left, or you are not one any more.",
    instead: (
      <>
        Reload the page. If you are still an administrator, check <a href="#/admin/admins">Admins</a>.
      </>
    ),
  },
  start_over_running: {
    why: "This account is starting over with a new key just now.",
    instead: "Wait until that is done, usually a few minutes and at most a day, then try again. To stop its syncing meanwhile, disable the account.",
  },
};

function Refused({ code }: { code: Refusal }) {
  return (
    <div data-testid="delete-refused">
      <Banner level="warn" title={"This account cannot be deleted now. " + REFUSED[code].why}>
        {REFUSED[code].instead}
      </Banner>
    </div>
  );
}

const matches = (p: DeletionPreview, typed: string) =>
  p.confirm_with === "email" ? p.addresses.includes(typed.trim().toLowerCase()) : typed.trim() === p.name.trim();

/** For an account that is being deleted: nothing else on its page, only the way to how far it is. */
export function DeletingBox({ accountId }: { accountId: string }) {
  const q = useAsync(() => adm().deletionPreview(accountId), [accountId]);
  const id = q.data?.deletion_id;
  return (
    <div data-testid="delete-account">
      <Banner level="warn" title="This account is being deleted">
        Nothing can be added to it. It disappears from the list when the deletion is done.
        <p>
          <a class="btn" href={id ? "#/admin/deletions/" + id : "#/admin/deletions"}>
            See how far it is
          </a>
        </p>
      </Banner>
      {q.error && <ErrorBox error={q.error} retry={q.reload} />}
    </div>
  );
}

/** The last tile of the account page. */
export function DeleteAccount({ accountId }: { accountId: string }) {
  const q = useAsync(() => adm().deletionPreview(accountId), [accountId]);
  const [open, setOpen] = useState(false);
  // Cancel closes what opened: the keyboard goes back to the button that opened it
  const opener = useRef<HTMLButtonElement>(null);
  const [cancelled, setCancelled] = useState(false);
  useLayoutEffect(() => {
    if (cancelled && !open) opener.current?.focus();
  }, [cancelled, open]);
  const p = q.data;
  return (
    <div data-testid="delete-account">
      <p class="muted small">Removes the account and what the server holds about it, for good.</p>
      {q.error && <ErrorBox error={q.error} retry={q.reload} />}
      {!p && q.loading && <Loading what="Looking at what there is…" />}
      {p?.deletion_id ? (
        <p>
          This account is being deleted. <a href={"#/admin/deletions/" + p.deletion_id}>See how far it is</a>
        </p>
      ) : p?.refused ? (
        <Refused code={p.refused} />
      ) : (
        p &&
        (open ? (
          <Confirm accountId={accountId} preview={p} reload={q.reload} onCancel={() => (setOpen(false), setCancelled(true))} />
        ) : (
          <button
            ref={opener}
            class="btn danger"
            onClick={() => {
              q.reload();
              setOpen(true);
            }}
          >
            Delete this account…
          </button>
        ))
      )}
    </div>
  );
}

function Confirm({ accountId, preview: p, reload, onCancel }: { accountId: string; preview: DeletionPreview; reload: () => void; onCancel: () => void }) {
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  // a new button after a failed try
  const [tries, setTries] = useState(0);
  const ok = matches(p, typed);
  const first = useRef<HTMLParagraphElement>(null);
  useLayoutEffect(() => first.current?.focus(), []);
  const former = p.former_addresses ?? [];
  const every = [...p.addresses, ...former];
  const remove = async () => {
    setBusy(true);
    setError(null);
    try {
      const { deletion_id, remove_by_hand } = await adm().deleteAccount(accountId, typed.trim());
      deletedHere.set(deletion_id, every);
      if (remove_by_hand) byHand.set(deletion_id, remove_by_hand);
      go("/admin/deletions/" + deletion_id);
    } catch (e) {
      setBusy(false);
      setTries((t) => t + 1);
      // the reason may have changed since the page was loaded
      if (e instanceof ApiError && e.code in REFUSED) reload();
      else setError(e as Error);
    }
  };
  return (
    <div class="card pad stack delete-confirm">
      <p ref={first} tabIndex={-1}>
        <strong>Deletes {p.name} for good. This cannot be undone.</strong>
      </p>
      <div>
        <h3>What goes</h3>
        <ul>
          <li>
            {plural(p.emails, "email address", "email addresses")}
            {p.addresses.length > 0 && (
              <ul class="plain">
                {p.addresses.map((a) => (
                  <li key={a}>
                    <Email value={a} />
                  </li>
                ))}
              </ul>
            )}
          </li>
          {former.length > 0 && (
            <li data-testid="former-addresses">
              What stands under {former.length === 1 ? "an earlier address" : "earlier addresses"}, administrator rights included. Check that {former.length === 1 ? "it was" : "they were"} really this person's:
              <ul class="plain">
                {former.map((a) => (
                  <li key={a}>
                    <Email value={a} />
                  </li>
                ))}
              </ul>
            </li>
          )}
          <li>{plural(p.devices, "computer")}</li>
          <li>{plural(p.profiles, "synced profile")}, deleted ones included</li>
          <li>
            {n(p.versions)} {p.versions === 1 ? "version" : "versions"} of backups, {bytes(p.bytes)}
          </li>
          <li>Keys, settings, invitations, sign-up requests and administrator rights of this account</li>
        </ul>
      </div>
      <div>
        <h3>On their computers</h3>
        <p>The browser profiles stay as they are, and so do their bookmarks and passwords. Syncing stops, and foxsync there says the computer was removed.</p>
      </div>
      <div>
        <h3>What stays</h3>
        <ul>
          <li>Lines in the audit log: what happened and when, without name or address. They are kept as long as the log.</li>
          <li>A note that an account was deleted: the date, the numbers above and who did it. It is kept.</li>
          <li>The database's restore points still hold everything for up to 30 days. After restoring one, delete the account again.</li>
          <li>A file that another account holds too stays with that account.</li>
        </ul>
      </div>
      <LoginList addresses={every} />
      <label class="field">
        {p.confirm_with === "email" ? "Type one of its email addresses to confirm" : "Type the account name to confirm"}
        <input class="input mono" value={typed} autocomplete="off" spellcheck={false} disabled={busy} onInput={(e) => setTyped((e.target as HTMLInputElement).value)} />
        <span class="muted small" role="status">
          {typed.trim() !== "" && !ok ? "Does not match yet." : ""}
        </span>
      </label>
      {error && <ErrorBox error={error} what="Nothing was deleted" />}
      <div class="row">
        {ok && !busy ? (
          <HoldButton key={tries} label="Hold to delete the account" busyLabel="Deleting…" onDone={remove} />
        ) : (
          <button type="button" class="btn hold" disabled>
            {busy && <Spinner />} {busy ? "Deleting…" : "Hold to delete the account"}
          </button>
        )}
        <button type="button" class="btn" onClick={onCancel} disabled={busy}>
          Cancel
        </button>
      </div>
    </div>
  );
}

/** What foxsync cannot do by itself: an address somebody put on the sign-in rules by hand stays there. */
function LoginList({ addresses }: { addresses: string[] }) {
  return (
    <div data-testid="login-list">
      <h3>To do by hand</h3>
      <p>
        If you let these people in through your sign-in rules (for example a Cloudflare Access policy), take their addresses off there. foxsync takes off only what it added to a login list itself.
      </p>
      {addresses.length > 0 && <CopyButton text={addresses.join("\n")} label={addresses.length === 1 ? "Copy the address" : "Copy the addresses"} />}
    </div>
  );
}

// ---- progress ----

const MergedAway = () => (
  <Banner level="warn" title="Part of this account was merged into another one">
    What moved there was not deleted. Find that account under <a href="#/admin/accounts">Accounts</a> and delete those profiles there.
  </Banner>
);

const STEPS: { steps: DeletionStep[]; label: string; counted?: string }[] = [
  { steps: ["profiles"], label: "Profiles and their versions", counted: "profiles" },
  { steps: ["blobs"], label: "Backup files", counted: "files" },
  { steps: ["audit", "rest"], label: "Audit log and remaining records" },
  { steps: ["sweep"], label: "Second check, then the account itself" },
];

const stepLabel = (s: DeletionStep) => STEPS.find((x) => x.steps.includes(s))!.label;

const waiting = (d: Deletion) => d.state === "running" && d.step === "sweep" && d.waits_until !== null && d.waits_until > Date.now();

/**
 * Reads the deletion and drives it while the page is open. The server goes on without the page, so while it waits for its
 * second round the page only looks now and then.
 */
function useDeletion(id: string) {
  const [data, setData] = useState<Deletion | null>(null);
  const [error, setError] = useState<Error | null>(null);
  const [round, setRound] = useState(0);
  useEffect(() => {
    let gone = false;
    let timer: number | undefined;
    const look = async (drive: boolean) => {
      try {
        let d = drive ? await adm().runDeletion(id) : await adm().deletion(id);
        if (gone) return;
        setData(d);
        setError(null);
        if (d.state !== "running") return; // failed: the server tries again, and so does the button
        const work = !waiting(d);
        timer = window.setTimeout(() => look(work), work ? (drive ? 2000 : 0) : 15_000);
      } catch (e) {
        if (gone) return;
        setError(e as Error);
        if (!(e instanceof ApiError && e.status >= 400 && e.status < 500)) timer = window.setTimeout(() => look(false), 10_000);
      }
    };
    look(round > 0);
    return () => {
      gone = true;
      window.clearTimeout(timer);
    };
  }, [id, round]);
  return { data, error, retry: () => setRound((r) => r + 1) };
}

const summary = (d: Deletion) => {
  const c = d.counts;
  return [
    plural(c.emails ?? 0, "email address", "email addresses"),
    plural(c.devices ?? 0, "computer"),
    plural(c.profiles ?? 0, "profile"),
    plural(c.versions ?? 0, "version"),
    bytes(c.bytes ?? 0),
  ].join(", ");
};

function Progress({ id }: { id: string }) {
  const { data: d, error, retry } = useDeletion(id);
  const addresses = deletedHere.get(id) ?? [];
  const at = d ? STEPS.findIndex((s) => s.steps.includes(d.step)) : 0;
  const title = !d ? "Deletion" : d.state === "done" ? "Account deleted" : d.name ? "Deleting " + d.name : "Deleting an account";
  return (
    <>
      <PageHead title={title} crumbs={[{ label: "Admin", href: "#/admin" }, { label: "Accounts", href: "#/admin/accounts" }, { label: "Deletions", href: "#/admin/deletions" }, { label: d?.name ?? "Deletion" }]} />
      {byHand.get(id)?.map((l) => (
        <Banner key={l.list_name ?? ""} level="warn" title="Remove by hand at Cloudflare">
          <span class="wrapany">
            {l.addresses.join(", ")} {l.addresses.length === 1 ? "is" : "are"} still on {l.list_name ? `the list ${l.list_name}` : "a login list used before"}, which is not connected now. Remove {l.addresses.length === 1 ? "it" : "them"} there, under
            Zero Trust, Lists. This is said only now.
          </span>
        </Banner>
      ))}
      {error && <ErrorBox error={error} retry={retry} />}
      {!d && !error && <Loading />}
      {d?.state === "done" && (
        <div class="card pad stack" data-testid="deletion-done">
          <p>
            <Pill level="ok">Done</Pill> Deleted <Time ms={d.finished_at} exact />.
          </p>
          <p>Removed: {summary(d)}.</p>
          {d.merged_away && <MergedAway />}
          <LoginList addresses={addresses} />
        </div>
      )}
      {d && d.state !== "done" && (
        <div class="stack">
          {d.state === "failed" && (
            <div class="banner bad" role="alert" data-testid="deletion-failed">
              <div>
                <div class="t">It stopped at “{stepLabel(d.step)}”</div>
                <div class="d">
                  {d.error_code && d.error_code !== "internal" ? friendlyError(500, d.error_code) : "The server had an error."} The account stays locked. The server tries again by itself
                  {d.retry_at && d.retry_at > Date.now() ? <>, next after <Time ms={d.retry_at} exact /></> : null}.
                </div>
                <p style="margin-top:8px">
                  <button class="btn" onClick={retry}>
                    Try again now
                  </button>
                </p>
              </div>
            </div>
          )}
          {d.merged_away && <MergedAway />}
          <div class="card pad">
            <ol class="deletion-steps">
              <li class="done">
                <span class="mark">
                  <IconCheck />
                </span>
                <span>Signed out everywhere, computers removed, addresses freed</span>
              </li>
              {STEPS.map((s, i) => (
                <li key={s.label} class={i < at ? "done" : i === at ? "now" : "todo"} aria-current={i === at ? "step" : undefined}>
                  <span class="mark">{i < at ? <IconCheck /> : i === at && d.state === "running" && !waiting(d) ? <Spinner label="Working" /> : null}</span>
                  <span>
                    {s.label}
                    <span class="sr">{i < at ? ", done" : i === at ? ", under way" : ", not started"}</span>
                    {i === at && s.counted && d.of > 0 && (
                      <span class="muted">
                        {" "}
                        · {n(d.done)} of {n(d.of)} {s.counted}
                      </span>
                    )}
                  </span>
                </li>
              ))}
            </ol>
          </div>
          {d.state === "running" && d.step === "sweep" && d.waits_until !== null ? (
            <p data-testid="deletion-waits">
              The server waits until <Time ms={d.waits_until} exact /> for requests that were already on their way. Then it checks once more and removes the account. It finishes by itself, at most 10 minutes after that; you can close this page.
            </p>
          ) : (
            <p class="muted" data-testid="deletion-goes-on">
              You can close this page.{" "}
              {d.state === "failed" ? "The server goes on by itself, waiting longer after each failure, up to 6 hours." : "The server continues every 10 minutes."}
            </p>
          )}
          {d.step !== "blobs" && !!d.files_waiting && <p>{plural(d.files_waiting, "backup file")} still to be removed from the storage. The deletion is done only when they are gone.</p>}
          {!!d.list_pending && <p>{plural(d.list_pending, "address", "addresses")} that foxsync put on the login list still to be taken off.</p>}
          <LoginList addresses={addresses} />
        </div>
      )}
    </>
  );
}

// ---- the list ----

const StatePill = ({ d }: { d: Deletion }) =>
  d.state === "done" ? <Pill level="ok">Done</Pill> : d.state === "failed" ? <Pill level="bad">Failed</Pill> : <Pill level="info">{d.step === "sweep" ? "Waiting for the second check" : "Under way"}</Pill>;

function Rows({ list, label }: { list: Deletion[]; label: string }) {
  return (
    <ul class="deletion-list card" aria-label={label}>
      {list.map((d) => (
        <li key={d.id}>
          <a href={"#/admin/deletions/" + d.id}>
            <span class="row">
              <strong>{d.name ?? "Deleted account"}</strong>
              <StatePill d={d} />
            </span>
            <span class="muted small">
              Asked <Time ms={d.requested_at} />
              {d.finished_at ? <>, done <Time ms={d.finished_at} exact /></> : null} · {summary(d)}
            </span>
          </a>
        </li>
      ))}
    </ul>
  );
}

function List() {
  const q = useAsync(() => adm().deletions(), []);
  const open = q.data?.filter((d) => d.state !== "done") ?? [];
  const finished = q.data?.filter((d) => d.state === "done") ?? [];
  return (
    <>
      <PageHead title="Account deletions" crumbs={[{ label: "Admin", href: "#/admin" }, { label: "Accounts", href: "#/admin/accounts" }, { label: "Deletions" }]}>
        <button class="btn" onClick={q.reload} disabled={q.loading}>
          {q.loading && <Spinner label="Refreshing" />} Refresh
        </button>
      </PageHead>
      {q.error && <ErrorBox error={q.error} retry={q.reload} />}
      {q.loading && !q.data && <Loading />}
      {q.data && q.data.length === 0 && (
        <Empty title="No account has been deleted">
          <p>
            To delete one, open it under <a href="#/admin/accounts">Accounts</a>.
          </p>
        </Empty>
      )}
      {open.length > 0 && (
        <section class="block">
          <header>
            <h2>Not finished</h2>
          </header>
          <Rows list={open} label="Not finished" />
        </section>
      )}
      {finished.length > 0 && (
        <section class="block">
          <header>
            <h2>Finished</h2>
            <span class="sub">Only the date and the numbers are kept here</span>
          </header>
          <Rows list={finished} label="Finished" />
        </section>
      )}
      {(q.data?.length ?? 0) > 0 && <p class="small muted">Addresses you let in by hand, in your sign-in rules, have to be taken off there by hand.</p>}
    </>
  );
}

/** `#/admin/deletions` and `#/admin/deletions/<id>`. */
export function Deletions({ id }: { id: string | undefined }) {
  return id ? <Progress key={id} id={id} /> : <List />;
}

/** On the list of accounts: the way to the deletions, and how many are not finished. */
export function DeletionsLink() {
  const q = useAsync(() => adm().deletions(), []);
  const open = q.data?.filter((d) => d.state !== "done").length ?? 0;
  return (
    <a class="btn" href="#/admin/deletions">
      Deletions{open > 0 ? ` (${open} not finished)` : ""}
    </a>
  );
}
