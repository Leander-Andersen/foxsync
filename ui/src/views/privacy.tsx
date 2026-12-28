// The privacy notice on the pages (design section 113): the banner until a person says they have read it, the card in
// Settings with the person's own data, and the administrator's page for who is responsible.
import { useEffect, useState } from "preact/hooks";
import { backend, isLocal, useAsync } from "../store";
import { Banner, ErrorBox, Loading, PageHead, useAction } from "../ui";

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
        <p class="muted small">To have your account and its data deleted, ask an administrator or the contact named in the privacy notice.</p>
        {a.error && <ErrorBox error={a.error} what="The file could not be made" />}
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
    </>
  );
}
