import { useState } from "preact/hooks";
import type { MailMethod, MailRegion, MailSettings, MailState, MailTest } from "../../adminapi/mail";
import { Email } from "../../email";
import { remote, session, toast, useAsync } from "../../store";
import { SettingsKeySetup } from "./SettingsKey";
import { Banner, ErrorBox, HoldButton, Loading, PageHead, Pill, Spinner, Time, useAction } from "../../ui";
import { clockTime } from "../../format";

const adm = () => remote().admin;

const REGIONS: [MailRegion, string, string][] = [
  ["eu", "European Union", "eu-api.smtp2go.com"],
  ["eu2", "EEA-hosted servers only", "eu2-api.smtp2go.com"],
  ["us", "United States", "us-api.smtp2go.com"],
  ["au", "Oceania", "au-api.smtp2go.com"],
  ["global", "Global (the nearest)", "api.smtp2go.com"],
];

/** Admin: the mail account foxsync sends through (DESIGN section 98). */
export function Mail() {
  const q = useAsync(() => adm().mail(), []);
  // what a save or removal answered is newer than what was loaded
  const [fresh, setFresh] = useState<MailState | null>(null);
  // the form starts again from the server's values after a save or removal
  const [version, setVersion] = useState(0);
  const d = fresh ?? q.data;
  const reload = async () => {
    try {
      setFresh(await adm().mail());
    } catch {
      q.reload();
    }
  };
  return (
    <>
      <PageHead title="Mail" sub="foxsync sends invitations through a mail account of yours: by SMTP at any provider, or through smtp2go's API.">
        {d && <StatePill d={d} />}
      </PageHead>
      {q.loading && !d && <Loading what="Loading the mail settings…" />}
      {q.error && !d && <ErrorBox error={q.error} retry={q.reload} what="Could not load the mail settings" />}
      {d && (
        <Settings
          key={version}
          d={d}
          reload={reload}
          changed={(s) => {
            setFresh(s);
            setVersion((v) => v + 1);
          }}
        />
      )}
    </>
  );
}

function StatePill({ d }: { d: MailState }) {
  if (!d.configured) return <Pill level="neutral">Not set up</Pill>;
  if (d.queue.stopped) return <Pill level="bad">Stopped</Pill>;
  if (d.queue.held) return <Pill level="warn">{d.queue.held.error === "limit" ? "Limit reached" : "Server not reached"}</Pill>;
  if ((d.method === "api" ? d.api_key_needed : d.password_needed) || d.secret_missing) return <Pill level="warn">Needs attention</Pill>;
  if (!d.last_test) return <Pill level="warn">Not tested</Pill>;
  return d.last_test.ok ? <Pill level="ok">Last test worked</Pill> : <Pill level="bad">Last test failed</Pill>;
}

function Settings({ d, reload, changed }: { d: MailState; reload: () => Promise<void>; changed: (s: MailState) => void }) {
  const [method, setMethod] = useState<MailMethod>(d.method);
  const [region, setRegion] = useState(d.api_region);
  const [apiKey, setApiKey] = useState("");
  const [whoToAsk, setWhoToAsk] = useState(d.who_to_ask);
  const [host, setHost] = useState(d.host);
  const [port, setPort] = useState(d.port);
  const [username, setUsername] = useState(d.username);
  const [password, setPassword] = useState("");
  const [fromName, setFromName] = useState(d.from_name);
  const [fromAddress, setFromAddress] = useState(d.from_address);
  const [perHour, setPerHour] = useState(String(d.per_hour));
  const [result, setResult] = useState<MailTest | null>(null);
  const save = useAction();
  const test = useAction();
  const remove = useAction();

  const api = method === "api";
  // the server's rule, said before it has to refuse: a saved password is for one server, port and user name
  const moved = d.has_password && (host.trim().toLowerCase().replace(/\.$/, "") !== d.host || port !== d.port || username !== d.username);
  const needPassword = !d.has_password || d.password_needed || moved;
  const needKey = !d.has_api_key || d.api_key_needed;
  const wayDirty = api ? region !== d.api_region || apiKey !== "" : moved || password !== "";
  const dirty = method !== d.method || wayDirty || fromName !== d.from_name || fromAddress !== d.from_address || perHour !== String(d.per_hour) || whoToAsk !== d.who_to_ask;
  // the key or password of the way in use
  const unreadable = d.method === "api" ? d.api_key_needed : d.password_needed;
  const secretName = d.method === "api" ? "API key" : "password";
  const off = d.secret_missing;

  const submit = async (e: Event) => {
    e.preventDefault();
    const s: MailSettings = { method, from_name: fromName, from_address: fromAddress.trim(), per_hour: Number(perHour), who_to_ask: whoToAsk };
    if (api) {
      s.api_region = region;
      if (apiKey.trim() !== "") s.api_key = apiKey.trim();
    } else {
      Object.assign(s, { host: host.trim(), port, username });
      if (password !== "") s.password = password;
    }
    const next = await save.run(() => adm().saveMail(s));
    if (next) {
      toast("Mail settings saved. Send a test mail to see that they work.");
      changed(next);
    }
  };
  const badHost = (save.error as { code?: string } | null)?.code === "invalid_host";
  const send = async () => {
    setResult(null);
    const r = await test.run(() => adm().testMail());
    if (r) setResult(r);
    await reload();
  };
  // the key is there now: the form starts again from what the server says
  const keyReady = async () => changed(await adm().mail());
  const value = (set: (v: string) => void) => (e: Event) => set((e.target as HTMLInputElement).value);
  const me = session()?.email;

  return (
    <>
      {off && (
        <div class="mail-note" data-testid="mail-no-key">
          <SettingsKeySetup title="One thing is missing before mail can be set up" why="The server needs a key to keep the mail password or API key safe. You do this once." onReady={keyReady} />
        </div>
      )}
      {d.queue.stopped && (
        <div class="mail-note" data-testid="mail-stopped">
          <Banner level="bad" title="No mail is being sent">
            <p>{d.queue.stopped.message}</p>
            <p>
              {d.queue.waiting === 1 ? "1 mail waits." : `${d.queue.waiting} mails wait.`} Put the settings below right and save. If they are right already, for example after{" "}
              {d.method === "api" ? "the key or the sender was put right at smtp2go" : "the password was changed back at the provider"}, send a test mail: when it arrives, sending starts again.
            </p>
            <p>
              <button type="button" class="btn" disabled={test.busy || dirty || off} onClick={send}>
                {test.busy && <Spinner label="Sending" />} Test and start again
              </button>
            </p>
          </Banner>
        </div>
      )}
      {d.queue.held && !d.queue.stopped && (
        <div class="mail-note" data-testid="mail-held">
          <Banner level="warn" title={d.queue.held.error === "limit" ? "A limit is reached" : d.method === "api" ? "smtp2go is not taking mail" : "The mail server cannot be reached"}>
            <p>{d.queue.held.message}</p>
            <p>
              No mail is lost: {d.queue.waiting === 1 ? "1 mail waits" : `${d.queue.waiting} mails wait`} and the server tries again at {clockTime(d.queue.held.until)}. A test mail that
              arrives, or saving the settings, starts sending at once.
            </p>
          </Banner>
        </div>
      )}
      {d.last_test && !d.last_test.ok && !d.queue.stopped && !d.queue.held && !result && (
        <div class="mail-note" data-testid="mail-last-failed">
          <Banner level="bad" title="The last test mail failed">
            {d.last_test.message} Put the settings below right, save, and send a test mail again.
          </Banner>
        </div>
      )}
      {unreadable && !off && (
        <div class="mail-note">
          <Banner level="warn" title={`Type the ${secretName} again`}>
            The server's SETTINGS_KEY was changed, so the saved {secretName} cannot be read any more. Type it below and save.
          </Banner>
        </div>
      )}

      <form class="card pad mail-form" onSubmit={submit} aria-label="Mail settings">
        <fieldset disabled={off}>
          <fieldset class="mail-port">
            <legend>How to send</legend>
            <label>
              <input type="radio" name="method" checked={!api} onChange={() => setMethod("smtp")} /> <span>SMTP (any provider)</span>
            </label>
            <label>
              <input type="radio" name="method" checked={api} onChange={() => setMethod("api")} /> <span>smtp2go API</span>
            </label>
            {d.configured && method !== d.method && <span class="hint">What was typed for the other way is kept until the mail settings are removed.</span>}
          </fieldset>
          {api ? (
            <>
              <label class="field">
                API key
                <input
                  class="input"
                  type="password"
                  key="api-key"
                  value={apiKey}
                  onInput={value(setApiKey)}
                  autocomplete="new-password"
                  placeholder={needKey ? "" : "Saved, type a new one to change it"}
                  required={needKey}
                  aria-describedby="mail-key-hint"
                />
                <span class="hint" id="mail-key-hint">
                  {needKey ? "Stored encrypted and never shown again." : "Saved. Type a new one to change it. It is never shown."}
                </span>
              </label>
              <label class="field">
                Region
                <select class="input" value={region} onChange={(e) => setRegion((e.target as HTMLSelectElement).value as MailRegion)}>
                  {REGIONS.map(([id, name]) => (
                    <option key={id} value={id}>
                      {name}
                    </option>
                  ))}
                </select>
                <span class="hint wrapany">The mail is handed to {REGIONS.find((r) => r[0] === region)?.[2]}.</span>
              </label>
            </>
          ) : (
            <>
              <label class="field">
                Server
                <input class="input" value={host} onInput={value(setHost)} placeholder="smtp.example.org" autocomplete="off" autocapitalize="off" spellcheck={false} required aria-invalid={badHost || undefined} aria-describedby={badHost ? "mail-host-error" : undefined} />
                {badHost && (
                  <span class="hint field-error" id="mail-host-error" role="alert">
                    {save.error!.message}
                  </span>
                )}
              </label>
              <fieldset class="mail-port">
                <legend>Port and security</legend>
                <label>
                  <input type="radio" name="port" checked={port === 465} onChange={() => setPort(465)} /> <span>465, encrypted from the start (TLS) (try this first)</span>
                </label>
                <label>
                  <input type="radio" name="port" checked={port === 587} onChange={() => setPort(587)} /> <span>587, encrypted after connecting (STARTTLS)</span>
                </label>
                <span class="hint">Nothing is ever sent without encryption.</span>
              </fieldset>
              <label class="field">
                User name
                <input class="input" value={username} onInput={value(setUsername)} autocomplete="off" autocapitalize="off" spellcheck={false} required />
              </label>
              <label class="field">
                Password
                <input
                  class="input"
                  type="password"
                  value={password}
                  onInput={value(setPassword)}
                  autocomplete="new-password"
                  placeholder={needPassword ? "" : "Saved, type a new one to change it"}
                  required={needPassword}
                  aria-describedby="mail-password-hint"
                />
                <span class="hint" id="mail-password-hint">
                  {moved
                    ? "Type the password again: a saved one is only used with the server, port and user name it was typed for."
                    : d.has_password && !d.password_needed
                      ? "Saved. Type a new one to change it. It is never shown."
                      : "Stored encrypted and never shown again."}
                </span>
              </label>
            </>
          )}
          <label class="field">
            Sender name
            <input class="input" value={fromName} onInput={value(setFromName)} maxLength={100} />
          </label>
          <label class="field">
            Sender address
            <input class="input" type="email" value={fromAddress} onInput={value(setFromAddress)} placeholder="foxsync@example.org" required />
            <span class="hint">{api ? "An address or domain you have verified at smtp2go." : "Most providers only accept the address of the user name, or one it may send from."}</span>
          </label>
          <label class="field">
            Mails an hour, at most
            <input class="input compact" type="number" min={1} max={2000} step={1} value={perHour} onInput={value(setPerHour)} required />
            <span class="hint">
              Also never more than {d.per_minute} a minute or {d.per_day} a day. Keep below what your provider allows.
            </span>
          </label>
          <label class="field">
            Who to ask (optional)
            <input class="input" value={whoToAsk} onInput={value(setWhoToAsk)} maxLength={200} placeholder="helpdesk@example.org" aria-describedby="mail-ask-hint" />
            <span class="hint wrapany" id="mail-ask-hint">
              An address or a line of text. The invitation then says “Questions? Ask {whoToAsk.trim() || "…"}.” Left empty, it says nothing about it.
            </span>
          </label>
        </fieldset>
        {save.error && !badHost && <ErrorBox error={save.error} what="Not saved" />}
        <div class="row mail-actions">
          <button class="btn primary" type="submit" disabled={off || save.busy || (d.configured && !dirty && !d.queue.stopped)}>
            {save.busy && <Spinner label="Saving" />} Save
          </button>
          <button class="btn" type="button" disabled={off || !d.configured || dirty || test.busy} onClick={send}>
            {test.busy && <Spinner label="Sending" />} Send a test mail to me
          </button>
        </div>
        <p class="hint">
          {!d.configured ? "Save first, then send a test mail." : dirty ? "Save your changes before sending a test mail." : me ? <>The test mail goes to <Email value={me} /> only.</> : "The test mail goes to your own address only."}
        </p>
        <div aria-live="polite">
          {result?.ok && (
            <Banner level="ok" title="Test mail sent">
              {d.method === "api" ? "smtp2go" : "The server"} took it for <Email value={result.to} />. If it is not in the inbox in a few minutes, look among the junk mail.
            </Banner>
          )}
          {result && !result.ok && (
            <Banner level="bad" title="The test mail was not sent">
              {result.message}
            </Banner>
          )}
          {test.error && <ErrorBox error={test.error} what="The test mail was not sent" />}
        </div>
      </form>

      {d.configured && (
        <section class="block" aria-label="State">
          <header>
            <h2>State</h2>
          </header>
          <dl class="card pad mail-state">
            <dt>Last test</dt>
            <dd data-testid="mail-last-test">
              {d.last_test ? (
                <>
                  {d.last_test.ok ? "Worked" : "Failed"}, <Time ms={d.last_test.at} />
                  {d.last_test.message && <span class="hint">{d.last_test.message}</span>}
                </>
              ) : (
                "None with these settings"
              )}
            </dd>
            <dt>Waiting to be sent</dt>
            <dd data-testid="mail-waiting">{d.queue.waiting}</dd>
            <dt>Could not be sent</dt>
            <dd data-testid="mail-failed">
              {d.queue.failed}
              {d.queue.failed > 0 && (
                <>
                  {" "}
                  <a href="#/admin/invites">See the invitations</a>
                </>
              )}
            </dd>
          </dl>
        </section>
      )}

      <section class="block" aria-label="Help">
        <header>
          <h2>What to type for common providers</h2>
        </header>
        <div class="card pad mail-help">
          <h3>smtp2go</h3>
          <p>
            First{" "}
            <a href="https://developers.smtp2go.com/docs/getting-started#sender-verification" target="_blank" rel="noreferrer">
              verify your sender domain
            </a>{" "}
            at smtp2go (Sending, Verified Senders). For the API, make a key only for foxsync under Sending, API Keys, and allow it nothing but sending mail (<code>/email/send</code>). Their free plan has a{" "}
            <a href="https://developers.smtp2go.com/docs/rate-limiting" target="_blank" rel="noreferrer">
              limit a day and a month
            </a>
            .
          </p>
          {!api && (
            <>
              <h3>Google (Gmail and Google Workspace)</h3>
              <p>
                Server <code>smtp.gmail.com</code>, port 465 or 587, your whole address as user name. Google needs an{" "}
                <a href="https://support.google.com/accounts/answer/185833" target="_blank" rel="noreferrer">
                  app password
                </a>
                , not your usual one; it asks for 2-Step Verification, and some work and school accounts do not offer it.
              </p>
              <h3>Microsoft 365</h3>
              <p>
                Server <code>smtp.office365.com</code>, port 587. “Authenticated SMTP” must be{" "}
                <a href="https://learn.microsoft.com/en-us/exchange/clients-and-mobile-in-exchange-online/authenticated-client-smtp-submission" target="_blank" rel="noreferrer">
                  switched on for the mailbox
                </a>
                . Microsoft{" "}
                <a href="https://techcommunity.microsoft.com/blog/exchange/updated-exchange-online-smtp-auth-basic-authentication-deprecation-timeline/4489835" target="_blank" rel="noreferrer">
                  plans to switch off signing in with a password
                </a>{" "}
                by default at the end of January 2027. An administrator can switch it on again for now.
              </p>
              <h3>Any other provider or mail service</h3>
              <p>
                Use the SMTP server, port, user name and password it gives for sending from programs. A relay that knows you by your network address instead of a password cannot be used: this server has
                no fixed address.
              </p>
            </>
          )}
        </div>
      </section>

      {d.configured && (
        <section class="block" aria-label="Remove">
          <header>
            <h2>Remove the mail settings</h2>
          </header>
          <div class="card pad">
            <p class="small">The saved password and API key are deleted and no mail is sent. Waiting mails stay and go out if you set mail up again.</p>
            <p>
              <HoldButton
                key={String(remove.error)}
                label="Hold to remove the mail settings"
                busyLabel="Removing…"
                onDone={async () => {
                  const ok = await remove.run(async () => (await adm().removeMail(), true));
                  if (ok) {
                    toast("The mail settings are removed.");
                    changed(await adm().mail());
                  }
                }}
              />
            </p>
            {remove.error && <ErrorBox error={remove.error} what="Not removed" />}
          </div>
        </section>
      )}
    </>
  );
}
