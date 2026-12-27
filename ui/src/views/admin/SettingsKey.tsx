// The one secret the server cannot make for itself (SETTINGS_KEY: the mail password or API key and the blocks of computers need
// it), set up without a terminal. The key is made here in the browser; it is never sent to this server and never stored.
import { useState } from "preact/hooks";
import { go, remote, toast } from "../../store";
import { CommandBox, CopyButton, ErrorBox, PageHead, Spinner, useAction } from "../../ui";

const DASHBOARD = "https://dash.cloudflare.com/?to=/:account/workers-and-pages";

/** 32 random bytes in base64, the form the server takes. */
export function makeKey(): string {
  return btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(32))));
}

export function SettingsKeySetup({ title, why, onReady }: { title: string; why: string; onReady: () => void | Promise<void> }) {
  const [key, setKey] = useState("");
  const [said, setSaid] = useState("");
  const a = useAction();
  const check = () =>
    a.run(async () => {
      setSaid("");
      const r = await remote().admin.settingsKey();
      if (r.state === "no_settings_key")
        return setSaid("The key is not there yet. It can take a minute after you select Deploy. The name must be exactly SETTINGS_KEY, on the Worker that serves this address. Then check again.");
      if (r.state === "invalid_settings_key")
        return setSaid("There is a secret called SETTINGS_KEY, but it is not a key foxsync can use. Give it a key made here as its value (all of it, nothing before or after), select Deploy, and check again.");
      if (r.password_locked_with_another)
        toast("A key is set, but not the one the saved mail password or API key was locked with. Type it again under Mail and save, or put the old key back.", false, true);
      else toast("The key is there.");
      await onReady();
    });
  return (
    <section class="card pad stack keysetup" aria-label={title} data-testid="key-setup">
      <h2>{title}</h2>
      <p>{why}</p>
      <ol class="stack">
        <li class="stack">
          {key === "" ? (
            <div>
              <button type="button" class="btn primary" onClick={() => setKey(makeKey())}>
                Make a key
              </button>
            </div>
          ) : (
            <div class="row keyrow">
              <input class="input mono" readOnly value={key} aria-label="The new key" data-testid="new-key" onFocus={(e) => (e.target as HTMLInputElement).select()} />
              <CopyButton text={key} what="the key" />
            </div>
          )}
          <span class="muted small">Keep a copy in your password manager. It is made in this browser, shown only here, and gone when you leave the page.</span>
        </li>
        <li class="stack">
          <span>
            Open the{" "}
            <a href={DASHBOARD} target="_blank" rel="noopener">
              Cloudflare dashboard
            </a>{" "}
            at <strong>Workers &amp; Pages</strong>. Select the Worker of this server (<span class="wrapany">{location.host}</span>), then <strong>Settings</strong>. Under <strong>Variables and Secrets</strong> select{" "}
            <strong>Add</strong>. Type: <strong>Secret</strong>. Variable name: <code>SETTINGS_KEY</code>. Value: the key. Select <strong>Deploy</strong>.
          </span>
          <div>
            <CopyButton text="SETTINGS_KEY" what="the name SETTINGS_KEY" label="Copy" />
          </div>
        </li>
        <li class="stack">
          <span>Come back here.</span>
          <div>
            <button type="button" class="btn" disabled={a.busy} onClick={check}>
              {a.busy && <Spinner label="Checking" />} Check again
            </button>
          </div>
        </li>
      </ol>
      <p role="status" class="keysaid">
        {said}
      </p>
      {a.error && <ErrorBox error={a.error} what="Could not ask the server" />}
      <details>
        <summary>With a terminal instead</summary>
        <p class="small">
          In the <code>worker</code> folder of foxsync, make a key with the first command and give it to the server with the second.
        </p>
        <CommandBox cmd="openssl rand -base64 32" />
        <CommandBox cmd="npx wrangler secret put SETTINGS_KEY" />
      </details>
    </section>
  );
}

/** The link to the same steps from where blocking is missing. */
export const SetUpBlocking = () => (
  <a class="btn sm" href="#/admin/devices/setup">
    Set up blocking
  </a>
);

export function BlockSetup() {
  return (
    <>
      <PageHead title="Set up blocking" crumbs={[{ label: "Computers", href: "#/admin/devices" }, { label: "Set up blocking" }]} />
      <SettingsKeySetup
        title="One thing is missing before computers can be blocked"
        why="The server needs a key to recognise a blocked computer again. You do this once."
        onReady={() => go("/admin/devices")}
      />
    </>
  );
}
