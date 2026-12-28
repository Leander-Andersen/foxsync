// The privacy notice on the pages (design section 113): the banner until a person says they have read it, the card in
// Settings with the person's own data, and the administrator's page for who is responsible.
import { useEffect, useState } from "preact/hooks";
import { backend, isLocal, useAsync } from "../store";
import { plural } from "../format";
import { Banner, ErrorBox, HoldButton, Loading, PageHead, useAction } from "../ui";

/** Shown until the account has confirmed the current version. Nothing waits for it: syncing goes on. */
export function PrivacyNotice() {
  const p = useAsync(() => backend.privacy(), []);
  const a = useAction();
  const [done, setDone] = useState(false);
  const d = p.data;
  if (done || !d || typeof d.version !== "number" || (d.seen ?? 0) >= d.version) return null;
  const read = async () => {
    if (await a.run(async () => (await backend.privacySeen(d.version), true))) setDone(true);
  };
  return (
    <div data-testid="privacy-notice" style="margin-bottom:12px">
      <Banner level="info" title={d.seen ? "The privacy notice has changed" : "Please read how your data is handled"}>
        <p>What you sync is encrypted on your computers; the server cannot read it. It does see some things about you and your computers.</p>
        <p>
          <a href={d.url} target="_blank" rel="noopener noreferrer">
            Read the privacy notice
          </a>
        </p>
        <p>
          <button type="button" class="btn primary" disabled={a.busy} onClick={read}>
            I have read it
          </button>
        </p>
        {a.error && <p>{a.error.message}</p>}
      </Banner>
    </div>
  );
}

/** Where the notice is. On the website it is a page of the same site; the local app asks its server for the address. */
export function PrivacyLink({ children }: { children: string }) {
  const [url, setUrl] = useState(isLocal() ? "" : "/privacy");
  useEffect(() => {
    if (isLocal()) backend.privacy().then((p) => setUrl(p.url ?? ""), () => {});
  }, []);
  if (!url) return null;
  return (
    <a href={url} target="_blank" rel="noopener noreferrer">
      {children}
    </a>
  );
}

const REFUSED_OWN: Record<string, string> = {
  bootstrap_admin: "The server's configuration names you as an administrator, so this account would come back. Whoever runs the server takes that out first.",
  last_admin: "You are the only administrator. Make somebody else an administrator first.",
  start_over_running: "This account is starting over with a new key just now. Try again when that is done.",
  own_account: "This account cannot be deleted now.",
};

/** Deleting one's own account, where the server's administrator allows it (design section 117). */
function OwnAccount() {
  const q = useAsync(() => backend.ownDeletion(), []);
  const [typed, setTyped] = useState("");
  const [gone, setGone] = useState(false);
  const [tries, setTries] = useState(0);
  const a = useAction();
  const send = useAction();
  const [sentCode, setSentCode] = useState(false);
  const [code, setCode] = useState("");
  const d = q.data;
  if (isLocal()) return <p class="muted small">To have your account deleted, use Settings on the website, or ask an administrator.</p>;
  if (!d) return null;
  if (!d.allowed)
    return (
      <p class="muted small" data-testid="own-delete-off">
        To have your account and its data deleted, ask {d.contact ? d.contact + " or an administrator" : "an administrator or the contact named in the privacy notice"}.
      </p>
    );
  if (d.no_mail)
    return (
      <p class="muted small" data-testid="own-delete-no-mail">
        Deleting your own account takes a code sent by mail, and this server cannot send mail just now. Ask {d.contact ? d.contact + " or an administrator" : "an administrator"}.
      </p>
    );
  if (gone)
    return (
      <Banner level="info" title="Your account is being deleted">
        You are signed out of it. It is done within half an hour.
      </Banner>
    );
  const ok = (d.emails ?? []).includes(typed.trim().toLowerCase()) && /^\s*(\d\s*){8}$/.test(code);
  const mailMe = async () => {
    if (await send.run(async () => (await backend.sendDeletionCode(), true))) {
      setSentCode(true);
      setCode("");
      a.clear();
    }
  };
  const remove = async () => {
    if (await a.run(async () => (await backend.deleteOwnAccount(typed.trim(), code), true))) setGone(true);
    else setTries((t) => t + 1);
  };
  return (
    <div data-testid="own-delete" style="margin-top:20px">
      <h4>Delete your account</h4>
      {d.refused ? (
        <p data-testid="own-delete-refused">{REFUSED_OWN[d.refused]}</p>
      ) : (
        <>
          <p>
            <strong>This cannot be undone.</strong> Your account, its {plural(d.devices ?? 0, "computer")}, {plural(d.profiles ?? 0, "synced profile")} and all backups on the server are deleted, with your
            keys. Syncing stops. The browser profiles on your computers stay as they are.
          </p>
          <p>To show that it is you, a code is mailed to the address you are signed in with.</p>
          <p>
            <button type="button" class="btn" disabled={send.busy} onClick={mailMe}>
              {sentCode ? "Send a new code" : "Send me a code"}
            </button>
          </p>
          {send.error && <ErrorBox error={send.error} what="No code was sent" />}
          {sentCode && (
            <>
              <p role="status">The code is on its way. It works for 10 minutes.</p>
              <label class="field">
                Code from the mail
                <input class="input mono" value={code} inputMode="numeric" autocomplete="one-time-code" maxLength={16} onInput={(e) => setCode((e.target as HTMLInputElement).value)} />
              </label>
              <label class="field">
                Type your email address to confirm
                <input class="input mono" value={typed} autocomplete="off" spellcheck={false} onInput={(e) => setTyped((e.target as HTMLInputElement).value)} />
              </label>
              <p>
                {ok && !a.busy ? (
                  <HoldButton key={tries} label="Hold to delete your account" busyLabel="Deleting…" onDone={() => void remove()} />
                ) : (
                  <button type="button" class="btn hold" disabled>
                    Hold to delete your account
                  </button>
                )}
              </p>
            </>
          )}
          {a.error && <ErrorBox error={a.error} what="Nothing was deleted" />}
        </>
      )}
    </div>
  );
}

/** The administrator's switch for it: off unless switched on. */
function SelfDeletionSetting() {
  const q = useAsync(async () => (isLocal() ? null : backend.selfDeletion()), []);
  const a = useAction();
  const [allowed, setAllowed] = useState<boolean | null>(null);
  const noMail = q.data?.mail === false;
  useEffect(() => {
    if (q.data) setAllowed(q.data.allowed);
  }, [q.data]);
  if (allowed === null) return null;
  return (
    <section class="block" data-testid="self-delete-setting">
      <header>
        <h3>Deleting one's own account</h3>
      </header>
      <div class="card pad">
        <label>
          <input
            type="checkbox"
            checked={allowed}
            disabled={a.busy || (noMail && !allowed)}
            onChange={async (e) => {
              const box = e.target as HTMLInputElement;
              const want = box.checked;
              setAllowed(want);
              const r = await a.run(() => backend.setSelfDeletion(want));
              setAllowed(r ? r.allowed : !want);
            }}
          />{" "}
          People may delete their own account and all its data
        </label>
        {noMail && (
          <p data-testid="self-delete-needs-mail">
            This takes mail: a person confirms with a code sent to them. <a href="#/admin/mail">Set up mail</a> first{allowed ? "; until then nobody can delete their own account" : ""}.
          </p>
        )}
        <p class="muted small">Off: only an administrator can delete an account. Leave it off where the data belongs to a company.</p>
        {a.error && <ErrorBox error={a.error} what="Not saved" />}
      </div>
    </section>
  );
}

export function PrivacyCard() {
  const a = useAction();
  const save = () =>
    a.run(async () => {
      const link = document.createElement("a");
      link.href = URL.createObjectURL(await backend.exportData());
      link.download = "foxsync-my-data.json";
      link.click();
      setTimeout(() => URL.revokeObjectURL(link.href), 10_000);
      return true;
    });
  return (
    <section class="block" aria-label="Your data" data-testid="privacy-card">
      <header>
        <h3>Your data</h3>
      </header>
      <div class="card pad">
        <p>
          <PrivacyLink>What this server stores about you, and your rights</PrivacyLink>
        </p>
        <p>Everything the server holds about your account, as a file you can read. What you sync is not in it: the server cannot read that.</p>
        <p>
          <button type="button" class="btn" disabled={a.busy} onClick={save}>
            Download my data
          </button>
        </p>
        {a.error && <ErrorBox error={a.error} what="The file could not be made" />}
        <OwnAccount />
      </div>
    </section>
  );
}

interface Who {
  name: string;
  contact: string;
  address: string;
  country: string;
  set: boolean;
}
const who = () => backend.privacyAdmin();

/** On every administrator's page while nobody is named. */
export function PrivacyTodo({ page }: { page: string }) {
  const w = useAsync(async () => (isLocal() ? null : who()), [page]);
  if (page === "privacy" || !w.data || w.data.set !== false) return null;
  return (
    <div data-testid="privacy-todo" style="margin-bottom:12px">
      <Banner level="warn" title="To do: say who is responsible for privacy">
        <p>
          The privacy notice has no name or contact yet. <a href="#/admin/privacy">Fill it in</a>
        </p>
      </Banner>
    </div>
  );
}

const FIELDS: { key: "name" | "contact" | "address" | "country"; label: string; max: number; hint: string }[] = [
  { key: "name", label: "Name of the person or organisation", max: 120, hint: "Who decides what this server is used for" },
  { key: "contact", label: "How to reach them", max: 200, hint: "An email address or other way to ask questions and use one's rights" },
  { key: "address", label: "Postal address", max: 300, hint: "" },
  { key: "country", label: "Country", max: 80, hint: "" },
];

export function PrivacyAdmin() {
  const w = useAsync(async () => (isLocal() ? null : who()), []);
  const a = useAction();
  const [form, setForm] = useState<Who | null>(null);
  const [saved, setSaved] = useState(false);
  useEffect(() => {
    if (w.data) setForm(w.data);
  }, [w.data]);
  const submit = async (e: Event) => {
    e.preventDefault();
    const r = await a.run(() => backend.setPrivacyAdmin(form!));
    if (r) {
      setForm(r);
      setSaved(true);
    }
  };
  return (
    <>
      <PageHead title="Privacy" sub="Who is responsible for this server. It is shown on the public privacy notice." />
      {isLocal() ? (
        <p>This is set on the website of your server.</p>
      ) : !form ? (
        w.error ? <ErrorBox error={w.error} retry={w.reload} /> : <Loading />
      ) : (
        <form class="card pad" onSubmit={submit}>
          {!form.set && <p>Nobody is named yet: the notice says so.</p>}
          {FIELDS.map((f) => (
            <p key={f.key}>
              <label>
                {f.label}
                {f.key === "address" ? (
                  <textarea class="input" rows={3} maxLength={f.max} value={form[f.key]} onInput={(e) => (setSaved(false), setForm({ ...form, [f.key]: (e.target as HTMLTextAreaElement).value }))} />
                ) : (
                  <input class="input" maxLength={f.max} value={form[f.key]} onInput={(e) => (setSaved(false), setForm({ ...form, [f.key]: (e.target as HTMLInputElement).value }))} />
                )}
              </label>
              {f.hint && <span class="muted small">{f.hint}</span>}
            </p>
          ))}
          <p>
            <button type="submit" class="btn primary" disabled={a.busy}>
              Save
            </button>{" "}
            <PrivacyLink>See the notice</PrivacyLink>
          </p>
          {saved && <p role="status">Saved.</p>}
          {a.error && <ErrorBox error={a.error} what="Not saved" />}
        </form>
      )}
      <SelfDeletionSetting />
    </>
  );
}
