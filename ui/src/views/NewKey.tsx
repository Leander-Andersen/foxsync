import { localTime } from "../time";
import { useEffect, useState, useRef } from "preact/hooks";
import { ApiError } from "../backend";
import { purgeApi, type StartOverStatus } from "../purgeApi";
import { isLocal, refresh, useAsync, parseHash } from "../store";
import { Banner, HoldButton, Spinner } from "../ui";

/**
 * "Start over with a new key" (DESIGN section 93), for an account whose recovery key is lost and whose key no computer
 * has. Website only. Shows nothing for an account that has no key.
 */
export function NewKey() {
  return isLocal() ? null : <Web />;
}

const list = (names: string[]) => names.join(", ");

const cannotSay = {
  never: "runs an older foxsync that cannot say whether it has the key. Open foxsync there and let it update, or remove it if it no longer works.",
  old: "has not said lately whether it has the key. Open foxsync there, or remove it if it no longer works.",
  more: "holds more keys than it can report, so it cannot say whether it has the lost one. Show the recovery key there, or remove it.",
};

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

function message(e: unknown): string {
  const x = e as ApiError;
  if (x.code === "name_mismatch") return "That is not the name of this account. Nothing was deleted.";
  if (x.code === "key_not_lost") return `${list((x.extra?.computers as string[]) ?? [])} has the key, so it is not lost. Nothing was deleted.`;
  if (x.code === "computers_cannot_say") return `${list((x.extra?.computers as string[]) ?? [])} cannot say whether it has the key. Nothing was deleted.`;
  if (x.code === "conflict_retry") return "Something about the account changed meanwhile. Nothing was deleted; check the list and try again.";
  if (x.code === "computers_not_confirmed") return `The computers of this account changed meanwhile. Nothing was deleted; check the list and tick again.`;
  if (x.code === "nothing_to_start_over") return "There is no key to replace any more.";
  return x.message;
}

function Web() {
  // the setup of a computer that has neither the recovery key nor another computer links here: open, and in view
  const asked = parseHash().query.get("lost") === "key";
  const scrolled = useRef(false);
  const shown = (el: HTMLElement | null) => {
    if (el && asked && !scrolled.current) {
      scrolled.current = true;
      el.scrollIntoView();
    }
  };
  const q = useAsync(() => purgeApi.startOverStatus(), []);
  const [working, setWorking] = useState(false);
  const [error, setError] = useState<string | null>(null);
  /** set once it is over: whether another key of the account stayed */
  const [done, setDone] = useState<{ kept: boolean } | null>(null);
  const [attempt, setAttempt] = useState(0);

  // `kept`: another key of the account stays. Told from before the deletion: a waiting computer can have made the new
  // key by the time the page looks again.
  const run = async (kept: boolean, name?: string, without?: string[]) => {
    setWorking(true);
    setError(null);
    try {
      let r = await purgeApi.startOver(name, without);
      // a growing pause: a file the server cannot remove just now is waited for, not asked about without end
      for (let wait = 500; r.running; wait = Math.min(wait * 2, 8000)) {
        await sleep(wait);
        r = await purgeApi.startOver();
      }
      setDone({ kept });
      await refresh();
    } catch (e) {
      setError(message(e));
      setAttempt((n) => n + 1);
      q.reload();
    } finally {
      setWorking(false);
    }
  };
  // a start over that was interrupted (page closed, connection lost) goes on by itself
  useEffect(() => {
    if (q.data?.running && !working && !done && !error) void run(q.data.has_key);
  }, [q.data?.running]);

  if (done) {
    return (
      <div class="newkey" data-testid="new-key-done">
        <Banner level="ok" title="The old synced data is deleted">
          {done.kept ? (
            "Profiles under your other key are as they were."
          ) : (
            <>
              Now open foxsync on one of <a href="#/devices">your computers</a>. It makes a new recovery key: save it. Then choose the profiles you want to sync.
            </>
          )}
        </Banner>
      </div>
    );
  }
  const s = q.data;
  if (working || s?.running) {
    return (
      <div class="newkey" data-testid="new-key-working">
        <Banner level="info" title="Deleting the old synced data">
          {error ? (
            <>
              {error}{" "}
              <button class="btn sm" onClick={() => void run(!!s?.has_key)}>
                Continue
              </button>
            </>
          ) : (
            <>
              <Spinner /> This continues by itself. If you close the page, the server goes on with it: right away while a computer of yours is waiting for a key, otherwise once a day. A new key can be made when it is done.
            </>
          )}
        </Banner>
      </div>
    );
  }
  if (!s || !s.has_key) return null;
  return (
    <details class="block newkey" data-testid="new-key" open={!!error || asked} ref={shown}>
      <summary>Lost your recovery key?</summary>
      <div class="card pad stack">
        {s.unknown.length > 0 ? <CannotSay s={s} /> : s.can_start ? <Offer s={s} key={attempt} onStart={(name, without) => void run(s.holders.length > 0, name, without)} /> : <NotLost s={s} />}
        {error && (
          <div role="alert">
            <Banner level="bad" title="Not started">
              {error}
            </Banner>
          </div>
        )}
      </div>
    </details>
  );
}

const LOST_BY_REMOVING = "Removing a computer stops its syncing. If it was the only one with the key and the recovery key is lost, what is synced can never be read again, only deleted.";

function NotLost({ s }: { s: StartOverStatus }) {
  if (s.holders.length === 0) return <p>There is no key to replace.</p>;
  const one = s.holders.length === 1;
  return (
    <>
      <p data-testid="new-key-held">
        The key is not lost: {list(s.holders.map((h) => h.name))} {one ? "has" : "have"} it, or {one ? "has" : "have"} synced with it. Open foxsync there, then Account, to show the recovery key or to share the key with another computer (<a href="#/devices">Computers</a>).
      </p>
      <p>
        Only if {one ? "that computer no longer works" : "those computers no longer work"}, remove {one ? "it" : "them"} on <a href="#/devices">Computers</a> first, then come back here. {LOST_BY_REMOVING}
      </p>
    </>
  );
}

function CannotSay({ s }: { s: StartOverStatus }) {
  return (
    <>
      <p>Not yet: before anything is deleted, every computer of this account has to have said which keys it holds.</p>
      <ul data-testid="new-key-silent">
        {s.unknown.map((c) => (
          <li key={c.id}>
            <strong>{c.name}</strong> {cannotSay[c.why]}
          </li>
        ))}
      </ul>
      <p>
        Computers are removed on <a href="#/devices">Computers</a>. {LOST_BY_REMOVING}
      </p>
    </>
  );
}

function Offer({ s, onStart }: { s: StartOverStatus; onStart: (name: string, without: string[]) => void }) {
  const [typed, setTyped] = useState("");
  const [ticked, setTicked] = useState<string[]>([]);
  const all = s.confirm.every((c) => ticked.includes(c.id));
  const match = typed.trim() === s.account_name.trim() && all;
  const partial = s.holders.length > 0;
  return (
    <>
      <p>
        If the recovery key is lost and no computer has the key any more, {partial ? "what only that key protects" : "your synced data"} can never be read again. You can delete it and start over with a new key.
      </p>
      {s.removed.length > 0 && (
        <Banner level="warn" title="Try these first">
          <span data-testid="new-key-removed">
            These had the key and were removed: {list(s.removed.map((d) => `${d.name} (removed ${localTime(d.revoked_at)})`))}. If one still exists, open foxsync on it, press Connect this computer again, and show the recovery key there (Account).
          </span>
        </Banner>
      )}
      <p>
        <strong>The synced copy on the server is deleted for ever.</strong> There is no undo and nobody can bring it back. The profiles in the browsers on your computers are not touched.
        {!partial && " Afterwards one computer makes a new recovery key, which you must save."}
      </p>
      {s.deletes.length > 0 && <p data-testid="new-key-deletes">Deleted: {list(s.deletes)}</p>}
      {partial && (
        <p>
          Kept: {s.keeps.length > 0 ? list(s.keeps) : "the other key"} (on {list(s.holders.map((h) => h.name))})
        </p>
      )}
      {s.confirm.length > 0 && (
        <fieldset class="stack" data-testid="new-key-confirm">
          <legend>foxsync on these computers reported no sign of the lost key. Tick each one to confirm. If you can show the recovery key on one of them, stop here.</legend>
          {s.confirm.map((c) => (
            <label key={c.id} class="check">
              <input type="checkbox" checked={ticked.includes(c.id)} onChange={(e) => setTicked((e.target as HTMLInputElement).checked ? [...ticked, c.id] : ticked.filter((x) => x !== c.id))} />
              <span>
                <strong>{c.name}</strong> {c.has_other_key ? "has another key; no sign of the lost one" : "no sign of the lost key"}
                <span class="muted small"> {c.last_seen_at ? `(last seen ${localTime(c.last_seen_at)})` : "(never seen)"}</span>
              </span>
            </label>
          ))}
        </fieldset>
      )}
      <label class="field">
        Type the account name <code>{s.account_name}</code> to confirm
        <input class="input" value={typed} onInput={(e) => setTyped((e.target as HTMLInputElement).value)} autocomplete="off" spellcheck={false} />
      </label>
      <div>
        {match ? (
          <HoldButton label="Delete and start over" busyLabel="Starting…" onDone={() => onStart(typed, ticked)} />
        ) : (
          <button class="btn" disabled>
            Delete and start over
          </button>
        )}
      </div>
    </>
  );
}
