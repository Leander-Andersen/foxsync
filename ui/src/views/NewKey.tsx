import { useEffect, useState } from "preact/hooks";
import { ApiError } from "../backend";
import { purgeApi, type StartOverStatus } from "../purgeApi";
import { isLocal, refresh, useAsync } from "../store";
import { Banner, HoldButton, Spinner } from "../ui";

/**
 * "Start over with a new key" (DESIGN section 93), for an account whose recovery key is lost and whose key no computer
 * has. Website only. Shows nothing for an account that has no key.
 */
export function NewKey() {
  return isLocal() ? null : <Web />;
}

const list = (names: string[]) => names.join(", ");

function message(e: unknown): string {
  const x = e as ApiError;
  if (x.code === "name_mismatch") return "That is not the name of this account. Nothing was deleted.";
  if (x.code === "key_not_lost") return `${list((x.extra?.computers as string[]) ?? [])} has the key, so it is not lost. Nothing was deleted.`;
  if (x.code === "conflict_retry") return "Something about the account changed meanwhile. Nothing was deleted; try again.";
  return x.message;
}

function Web() {
  const q = useAsync(() => purgeApi.startOverStatus(), []);
  const [working, setWorking] = useState(false);
  const [error, setError] = useState<string | null>(null);
  /** set once it is over: whether another key of the account stayed */
  const [done, setDone] = useState<{ kept: boolean } | null>(null);
  const [attempt, setAttempt] = useState(0);

  const run = async (name?: string) => {
    setWorking(true);
    setError(null);
    try {
      let r = await purgeApi.startOver(name);
      while (r.running) r = await purgeApi.startOver();
      const after = await purgeApi.startOverStatus();
      setDone({ kept: after.has_key });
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
    if (q.data?.running && !working && !done && !error) void run();
  }, [q.data?.running]);

  if (done) {
    return (
      <div data-testid="new-key-done">
        <Banner level="ok" title="The old synced data is deleted">
          {done.kept ? (
            "Profiles under your other key are as they were."
          ) : (
            <>
              Now open foxsync on one of <a href="#/devices">your computers</a>. It makes a new recovery key: save it. Then link the profiles you want to sync.
            </>
          )}
        </Banner>
      </div>
    );
  }
  const s = q.data;
  if (working || s?.running) {
    return (
      <div data-testid="new-key-working">
        <Banner level="info" title="Deleting the old synced data">
          {error ? (
            <>
              {error}{" "}
              <button class="btn sm" onClick={() => void run()}>
                Continue
              </button>
            </>
          ) : (
            <>
              <Spinner /> This continues by itself. If you close the page, open it again, or the server finishes it within a day. A new key can be made when it is done.
            </>
          )}
        </Banner>
      </div>
    );
  }
  if (!s || !s.has_key) return null;
  return (
    <details class="block" data-testid="new-key" open={!!error}>
      <summary>Lost your recovery key?</summary>
      <div class="card pad stack">
        {s.can_start ? <Offer s={s} key={attempt} onStart={(name) => void run(name)} /> : <NotLost s={s} />}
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

function NotLost({ s }: { s: StartOverStatus }) {
  if (s.holders.length === 0) return <p>There is no key to replace.</p>;
  return (
    <p data-testid="new-key-held">
      The key is not lost: {list(s.holders.map((h) => h.name))} {s.holders.length === 1 ? "has" : "have"} it. Open foxsync there to see the recovery key or to share the key with another computer. If {s.holders.length === 1 ? "that computer is" : "those computers are"} gone, remove{" "}
      {s.holders.length === 1 ? "it" : "them"} on <a href="#/devices">Devices</a> first, then come back here.
    </p>
  );
}

function Offer({ s, onStart }: { s: StartOverStatus; onStart: (name: string) => void }) {
  const [typed, setTyped] = useState("");
  const match = typed.trim() === s.account_name.trim();
  const partial = s.holders.length > 0;
  return (
    <>
      <p>
        If the recovery key is lost and no computer has the key any more, {partial ? "what only that key protects" : "your synced data"} can never be read again. You can delete it and start over with a new key.
      </p>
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
      <label class="field">
        Type the account name <code>{s.account_name}</code> to confirm
        <input class="input" value={typed} onInput={(e) => setTyped((e.target as HTMLInputElement).value)} autocomplete="off" spellcheck={false} />
      </label>
      <div>
        {match ? (
          <HoldButton label="Delete and start over" busyLabel="Starting…" onDone={() => onStart(typed)} />
        ) : (
          <button class="btn" disabled>
            Delete and start over
          </button>
        )}
      </div>
    </>
  );
}
