import { useEffect, useRef, useState } from "preact/hooks";
import { CHROMIUM_NOT_YET, ENROLL_CODE_MINUTES, familyName, isChromiumBrowser } from "../format";
import { local, useAsync } from "../store";
import { enqueueAdd, useQueue } from "../queue";
import type { Family, LocalProfile, SetupItem, SetupItemResult, SetupState } from "../types";
import { FAMILIES, familiesOf, SINGLE_PROFILE } from "../types";
import { Banner, Chip, CopyButton, ErrorBox, HoldButton, IconCheck, IconFox, Loading, Pill, ProgressLines, Spinner, useAction } from "../ui";
import { DiagGate } from "./Diagnostics";
import { KeyOfferForm } from "./KeyConfirm";
import { SignInQuestion } from "./SignIn";
import { RecoveryKeyField } from "./RecoveryKey";

/**
 * First-run walkthrough of the local app. It replaces the terminal steps (foxsync enroll, the recovery key
 * on the terminal, share-key, link, push) with four screens: connect, key, profiles, done. Each screen's
 * actions are plain buttons; nothing needs a keyboard shortcut or a command.
 */
const STEPS = ["Connect", "Key", "Profiles", "Done"] as const;

function stepIndex(stage: string): number {
  switch (stage) {
    case "server":
    case "enroll":
    case "account":
      return 0;
    case "key":
    case "recovery":
      return 1;
    case "profiles":
      return 2;
    default:
      return 3;
  }
}

export function Setup({ onFinished }: { onFinished: () => void }) {
  const [st, setSt] = useState<SetupState | null>(null);
  const [err, setErr] = useState<Error | null>(null);
  const [done, setDone] = useState(false); // the Done screen, shown after profiles were started
  const stopped = useRef(false);
  // Once the profile step was shown it stays until the owner leaves it: linking creates a mapping, which makes the
  // device's stage "done" while the first upload / download is still running (and would hide per-profile errors).
  const sawProfiles = useRef(false);

  const load = async () => {
    try {
      setSt(await local().setup());
      setErr(null);
    } catch (e) {
      setErr(e as Error);
    }
  };
  useEffect(() => {
    stopped.current = false;
    void load();
    // follow the background enrollment / key wait
    const t = setInterval(() => {
      if (!stopped.current && document.visibilityState === "visible") void load();
    }, 1500);
    return () => {
      stopped.current = true;
      clearInterval(t);
    };
  }, []);

  if (err && !st) return <ErrorBox error={err} retry={load} what="Could not load the setup" />;
  if (!st) return <Loading what="Preparing the setup…" />;
  if (st.stage === "profiles") sawProfiles.current = true;
  // a new approval or a key that is missing comes before whatever was shown last
  const stage = st.stage === "enroll" || st.stage === "account" || st.stage === "key" ? st.stage : done ? "done" : sawProfiles.current ? "profiles" : st.stage;
  const idx = stepIndex(stage);
  let body;
  switch (stage) {
    case "server":
      body = <ServerStep st={st} reload={load} />;
      break;
    case "enroll":
      body = <EnrollStep st={st} reload={load} />;
      break;
    case "account":
      body = <AccountStep st={st} reload={load} />;
      break;
    case "key":
      body = <KeyStep st={st} reload={load} />;
      break;
    case "recovery":
      body = <RecoveryStep st={st} reload={load} />;
      break;
    case "profiles":
      body = <ProfilesStep reload={load} onStarted={() => setDone(true)} onSkip={onFinished} />;
      break;
    default:
      body = <DoneStep onFinished={onFinished} server={st.server} />;
  }
  // asked once, when the computer is connected and unlocked, before the profiles (DESIGN section 101)
  body = <DiagGate on={stage === "profiles" || stage === "done"}>{body}</DiagGate>;
  // which server this is, on every step until the computer is set up (the first step is where it is typed)
  const serverHost = stage === "server" || stage === "done" ? "" : hostOf(st.onboarding.server || st.server);
  return (
    <div class="wizard">
      <div class="wizard-head">
        <IconFox class="wizard-logo" />
        <div>
          <h1>Set up foxsync</h1>
          <p class="muted">A few steps and your browser profiles sync between your computers.</p>
        </div>
      </div>
      <ol class="steps" aria-label="Setup progress">
        {STEPS.map((s, i) => (
          <li key={s} aria-current={i === idx ? "step" : undefined} class={i < idx ? "done" : i === idx ? "cur" : ""}>
            <span class="n">{i < idx ? <IconCheck /> : i + 1}</span> {s}
          </li>
        ))}
      </ol>
      {serverHost && (
        <p class="small muted wrapany" data-testid="setup-server">
          Server: <strong class="mono">{serverHost}</strong>
        </p>
      )}
      <div class="card pad stack wizard-body" data-step={stage || "done"}>
        {body}
      </div>
    </div>
  );
}

function hostOf(address: string): string {
  try {
    return new URL(address).host;
  } catch {
    return address;
  }
}

// ---- 1. connect ----

function ServerStep({ st, reload, onBack }: { st: SetupState; reload: () => Promise<void>; onBack?: () => void }) {
  const ob = st.onboarding;
  const [server, setServer] = useState(st.server || ob.server || "");
  const a = useAction();
  const asking = ob.state === "idle" && !!ob.server;
  const go = async () => {
    const ok = await a.run(async () => {
      await local().setupStart(server.trim());
      return true;
    });
    await reload();
    if (ok) onBack?.();
  };
  return (
    <>
      <h2>Where is your foxsync server?</h2>
      {!st.server_fixed && (
        <p>Enter the address you were given, for example <code>https://foxsync.example.com</code>.</p>
      )}
      <label class="field">
        Server address
        <input
          class="input mono"
          value={server}
          disabled={st.server_fixed}
          autofocus
          spellcheck={false}
          placeholder="https://foxsync.example.com"
          onInput={(e) => setServer((e.target as HTMLInputElement).value)}
          onKeyDown={(e) => e.key === "Enter" && server.trim() && !a.busy && go()}
        />
        {st.server_fixed && <span class="small muted" data-testid="server-fixed">Set by your administrator</span>}
      </label>
      {a.error && <ErrorBox error={a.error} what="Could not use that address" />}
      {!onBack && ob.state === "error" && <Banner level="bad" title={ob.message ?? "Could not reach the server."} />}
      {asking && !onBack && <Loading what={`Asking ${ob.server}…`} />}
      <div class="row">
        <button class="btn primary big" disabled={a.busy || !server.trim()} onClick={go}>
          {a.busy && <Spinner />} Continue
        </button>
        {onBack && (
          <button class="btn" onClick={onBack}>
            Back
          </button>
        )}
      </div>
    </>
  );
}

/** The server no longer accepts this computer while it is being set up: the same way back as on the overview. */
function Removed({ reload }: { reload: () => Promise<void> }) {
  const a = useAction();
  const again = async () => {
    await a.run(() => local().setupAgain());
    await reload();
  };
  return (
    <>
      <h2>This computer was removed from your account</h2>
      <Banner level="bad" title="The server no longer accepts it">
        Connect it again and approve it like a new computer. Nothing on this computer was deleted.
      </Banner>
      {a.error && <ErrorBox error={a.error} what="Could not get an approval code" />}
      <div class="row">
        <button class="btn primary big" data-testid="connect-again" disabled={a.busy} onClick={again}>
          {a.busy && <Spinner />} Connect this computer again
        </button>
      </div>
    </>
  );
}

// ---- another account approved (design 91) ----

function AccountStep({ st, reload }: { st: SetupState; reload: () => Promise<void> }) {
  const ob = st.onboarding;
  const started = useRef(false);
  const a = useAction();
  const call = async (f: () => Promise<void>) => {
    await a.run(f);
    await reload();
  };
  useEffect(() => {
    if ((ob.state === "idle" || ob.state === "error") && !started.current) {
      started.current = true;
      void call(() => local().setupStart());
    }
  }, [ob.state]);
  if (ob.state === "revoked") return <Removed reload={reload} />;
  if (ob.state === "error")
    return (
      <>
        <h2>Could not check the account</h2>
        <Banner level="bad" title={ob.message ?? "Error"}>
          Nothing syncs until this is done. Your data is not affected.
        </Banner>
        <div class="row">
          <button class="btn primary" onClick={() => call(() => local().setupStart())}>
            Try again
          </button>
        </div>
      </>
    );
  if (ob.state !== "other_account") return <Loading what="Checking which account approved this computer…" />;
  const now = ob.account || "this account";
  return (
    <>
      <h2>Another account approved this computer</h2>
      <Banner level="warn" title={`Approved by the account "${now}"`}>
        The profiles synced on this computer belong to {ob.old_account ? `the account "${ob.old_account}"` : "another account"}. Nothing syncs until you choose.
      </Banner>
      {a.error && <ErrorBox error={a.error} />}
      <div class="choices">
        <section class="choice">
          <h3>Use the right account</h3>
          <p class="muted small">
            Get a new code and approve it while signed in to {ob.old_account ? `"${ob.old_account}"` : "the account of these profiles"}. The other account still lists this computer: remove it there under Computers.
          </p>
          <div class="row">
            <button class="btn primary" data-testid="account-again" disabled={a.busy} onClick={() => call(() => local().setupAgain())}>
              Connect again
            </button>
          </div>
        </section>
        <section class="choice">
          <h3>Go on with "{now}"</h3>
          <p class="muted small">The profiles of the other account stop syncing on this computer. Their browser data stays here untouched, and they stay in that account.</p>
          <div class="row">
            <HoldButton label={`Stop syncing them and go on with "${now}"`} busyLabel="Stopping…" onDone={() => void call(() => local().setupUseAccount())} />
          </div>
        </section>
      </div>
    </>
  );
}

/** Only http(s) links to the configured server are rendered as links. */
export function safeApproveUrl(url: string | undefined, server: string): string | null {
  if (!url) return null;
  try {
    const u = new URL(url);
    const s = new URL(server);
    if ((u.protocol === "https:" || u.protocol === "http:") && u.origin === s.origin) return u.href;
  } catch {
    /* fall through */
  }
  return null;
}

function EnrollStep({ st, reload }: { st: SetupState; reload: () => Promise<void> }) {
  const ob = st.onboarding;
  const started = useRef(false);
  const a = useAction();
  const [changing, setChanging] = useState(false); // the address field, while the computer is not enrolled
  const start = async () => {
    await a.run(() => local().setupStart());
    await reload();
  };
  // An expired code (not a denied one) is replaced by itself once: approving still needs a person, so nothing is weakened.
  const renewed = useRef(false);
  const [wasRenewed, setWasRenewed] = useState(false);
  useEffect(() => {
    if (ob.state === "idle" && !started.current) {
      started.current = true;
      void start();
    }
    if (ob.state === "expired" && !renewed.current) {
      renewed.current = true;
      setWasRenewed(true);
      void start();
    }
    if (ob.state === "waiting_approval") renewed.current = false;
  }, [ob.state]);
  const link = safeApproveUrl(ob.approve_url, ob.server || st.server);
  // "Connect again" was chosen and is not wanted after all (denied, expired, or a change of mind)
  const goBack = st.can_go_back && (
    <button
      class="btn"
      data-testid="go-back"
      disabled={a.busy}
      onClick={async () => {
        await a.run(() => local().setupCancel());
        await reload();
      }}
    >
      Go back
    </button>
  );
  if (changing) return <ServerStep st={st} reload={reload} onBack={() => setChanging(false)} />;
  const otherAddress = !st.enrolled && (
    <p class="small">
      Server: <code>{ob.server || st.server}</code>{" "}
      <button class="btn sm" data-testid="change-address" onClick={() => setChanging(true)}>
        Change the server address
      </button>
    </p>
  );
  if (ob.state === "denied" || ob.state === "expired" || ob.state === "error")
    return (
      <>
        <h2>{ob.blocked ? "This computer is blocked" : ob.state === "denied" ? "The request was refused" : ob.state === "expired" ? "The code expired" : "Something went wrong"}</h2>
        <Banner level={ob.state === "error" ? "bad" : "warn"} title={ob.message ?? "Connecting did not finish."}>
          {ob.blocked ? (
            <>
              Nothing was changed on this computer. Ask your administrator{ob.user_code && <>, and give them the code <strong class="mono">{ob.user_code}</strong> and the time</>}. When they have let it in, get a new code.
            </>
          ) : (
            "Nothing was changed on this computer. You can get a new code and try again."
          )}
        </Banner>
        {a.error && <ErrorBox error={a.error} />}
        <div class="row">
          <button class={"btn big" + (ob.blocked ? "" : " primary")} disabled={a.busy} onClick={start}>
            Get a new code
          </button>
          {goBack}
        </div>
        {otherAddress}
      </>
    );
  if (ob.state !== "waiting_approval")
    return (
      <>
        <h2>Connecting to your server…</h2>
        <Loading what={`Asking ${ob.server || st.server || "the server"} for an approval code…`} />
        {otherAddress}
      </>
    );
  return (
    <>
      <h2>Approve this computer</h2>
      {wasRenewed && <Banner level="info" title="The previous code expired, so this is a new one." />}
      <p>
        Open the approval page, sign in, and approve <strong>{ob.device_name || "this computer"}</strong>. Check that the code there matches this one.
      </p>
      <div class="bigcode" aria-label="Approval code" data-testid="approve-code">
        {ob.user_code}
      </div>
      <div class="row">
        {link ? (
          <a class="btn primary big" href={link} target="_blank" rel="noopener noreferrer" data-testid="approve-link">
            Open the approval page
          </a>
        ) : (
          <span class="muted">Open the approval page of your server and enter the code.</span>
        )}
        <CopyButton text={ob.user_code ?? ""} label="Copy code" size="" />
        {goBack}
      </div>
      <p class="muted small">
        <Spinner /> Waiting for approval. This page continues by itself. The code is valid for {ENROLL_CODE_MINUTES} minutes.
      </p>
      <ComputerNameField key={ob.device_name} current={ob.device_name ?? ""} reload={reload} />
      {ob.fingerprint && (
        <details class="muted small">
          <summary>Details</summary>
          This computer's own code: <code>{ob.fingerprint}</code>
        </details>
      )}
      {otherAddress}
    </>
  );
}

/** The name the computer asks to be connected with. Another name asks again, so it comes with a new approval code. */
function ComputerNameField({ current, reload }: { current: string; reload: () => Promise<void> }) {
  const [name, setName] = useState(current);
  const a = useAction();
  const n = name.trim();
  const changed = n !== current && n.length > 0;
  const use = async () => {
    await a.run(() => local().setupStart("", n));
    await reload();
  };
  return (
    <div>
      <label class="field">
        Name of this computer
        <input class="input" value={name} maxLength={64} data-testid="computer-name" onInput={(e) => setName((e.target as HTMLInputElement).value)} onKeyDown={(e) => e.key === "Enter" && changed && !a.busy && use()} />
      </label>
      <div class="row">
        <span class="muted small">Choose a name you will recognise, like Laptop.</span>
        {changed && (
          <button class="btn sm" disabled={a.busy} onClick={use}>
            {a.busy && <Spinner />} Use this name (new code)
          </button>
        )}
      </div>
      {a.error && <ErrorBox error={a.error} what="Could not use that name" />}
    </div>
  );
}

// ---- 2. key ----

function KeyStep({ st, reload }: { st: SetupState; reload: () => Promise<void> }) {
  const ob = st.onboarding;
  const started = useRef(false);
  const a = useAction();
  const start = async () => {
    await a.run(() => local().setupStart());
    await reload();
  };
  useEffect(() => {
    // "done" too: a walkthrough that ended earlier in this run, and the key has been replaced since
    if ((ob.state === "idle" || ob.state === "error" || ob.state === "done") && !started.current) {
      started.current = true;
      void start();
    }
  }, [ob.state]);
  const again = async () => {
    await a.run(() => local().setupAgain());
    await reload();
  };
  if (ob.state === "revoked") return <Removed reload={reload} />;
  if (ob.state === "error")
    return (
      <>
        <h2>Could not set up the encryption key</h2>
        <Banner level="bad" title={ob.message ?? "Error"}>
          Your data is not affected. Try again.
        </Banner>
        <div class="row">
          <button class="btn primary" onClick={start}>
            Try again
          </button>
        </div>
      </>
    );
  return (
    <>
      <h2>Unlock your encrypted profiles on this computer</h2>
      <p>
        Your profiles are encrypted before they leave your computers, and the server cannot read them. This computer needs your account key. Choose how to get it.
      </p>
      <p data-testid="approved-by">
        {ob.account ? (
          <>
            Approved by the account <strong>{ob.account}</strong>.{" "}
          </>
        ) : null}
        <button class="btn sm" data-testid="wrong-account" disabled={a.busy} onClick={again}>
          Wrong account? Connect again
        </button>
      </p>
      {a.error && <ErrorBox error={a.error} what="Could not get an approval code" />}
      <div class="choices">
        <section class="choice" aria-labelledby="choice-rk" data-testid="choice-recovery">
          <h3 id="choice-rk">Unlock with recovery key</h3>
          <p class="muted small">Use the recovery key you saved when you set up your first computer.</p>
          <RecoveryKeyField onDone={() => void reload()} />
        </section>
        <section class="choice" aria-labelledby="choice-share" data-testid="choice-share">
          <h3 id="choice-share">Get it from another computer</h3>
          <ol class="how">
            <li>
              On your other computer, open <strong>foxsync</strong> (the fox icon near the clock, or the Start or application menu).
            </li>
            <li>
              Go to <strong>Computers</strong> and choose <strong>Share key…</strong> next to <strong>{ob.device_name || st.device_name || "this computer"}</strong>.
            </li>
            <li>Type the code below there.</li>
          </ol>
          <div class="bigcode" aria-label="Code of this computer" data-testid="fingerprint">
            {ob.fingerprint ?? "…"}
          </div>
          {(ob.pending_keys ?? []).length > 0 ? (
            <Banner level="warn" title="The key arrived. One more code and you are done">
              <KeyOfferForm keys={ob.pending_keys ?? []} computer={ob.device_name || st.device_name} onDone={reload} />
            </Banner>
          ) : (
            <p class="muted small">
              <Spinner /> Waiting. This page continues by itself as soon as the key arrives.
            </p>
          )}
        </section>
      </div>
      <section class="neither" data-testid="choice-neither">
        <p>
          <strong>I have neither.</strong> If the recovery key is lost and no computer of yours has the key, the synced copy cannot be opened again. You can delete it and start over; the browsers on your computers keep everything they have.
        </p>
        {safeApproveUrl(st.server + "/app/#/account?lost=key", st.server) && (
          <a class="btn" data-testid="start-over-link" href={safeApproveUrl(st.server + "/app/#/account?lost=key", st.server)!} target="_blank" rel="noopener noreferrer">
            Start over on the website
          </a>
        )}
      </section>
    </>
  );
}

function RecoveryStep({ st, reload }: { st: SetupState; reload: () => Promise<void> }) {
  const [ack, setAck] = useState(false);
  const a = useAction();
  const key = st.recovery_key ?? "";
  const save = () => {
    const d = new Date();
    const date = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
    const about = [`Server: ${st.server}`, st.onboarding.account ? `Account: ${st.onboarding.account}` : "", `Saved: ${date}`].filter(Boolean).join("\n");
    const blob = new Blob(["foxsync recovery key\n\n" + key + "\n\n" + about + "\n\nType this key when foxsync asks for it on a new computer.\nKeep this file somewhere safe and private. Anyone with it can read your synced browser data.\n"], { type: "text/plain" });
    const url = URL.createObjectURL(blob);
    const el = document.createElement("a");
    el.href = url;
    el.download = "foxsync-recovery-key.txt";
    el.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };
  const confirm = async () => {
    await a.run(() => local().setupConfirmRecovery());
    await reload();
  };
  return (
    <>
      <h2>Save your recovery key</h2>
      <p>
        This is the first computer of your account, so foxsync just created its encryption key. The recovery key is the <strong>only way</strong> to get your data back if you lose every computer. foxsync cannot recover it for you.
      </p>
      <div class="keybox mono" data-testid="recovery-key" aria-label="Recovery key">
        {key}
      </div>
      <div class="row">
        <CopyButton text={key} size="" />
        <button class="btn" onClick={save}>
          Save as a file
        </button>
      </div>
      <p class="muted small">Keep it in your password manager, or save the file and print it. Do not keep it only on this computer.</p>
      <label class="row check">
        <input type="checkbox" checked={ack} onChange={(e) => setAck((e.target as HTMLInputElement).checked)} /> I have saved my recovery key somewhere safe
      </label>
      {a.error && <ErrorBox error={a.error} />}
      <div class="row">
        <button class="btn primary big" disabled={!ack || a.busy} onClick={confirm}>
          {a.busy && <Spinner />} Continue
        </button>
      </div>
    </>
  );
}

// ---- 3. profiles ----

interface Row {
  p: LocalProfile;
  on: boolean;
  name: string;
}

/** What one synced profile becomes here: "add:<browser>" (a profile of its own), "into:<path>" or "no". */
type Choices = Record<string, string>;

const usableHere = (p: LocalProfile) => p.exists && !p.empty && !p.legacy && !p.logical_id;
const folderName = (path: string) => path.split(/[\\/]/).pop() ?? path;

function ProfilesStep({ reload, onStarted, onSkip }: { reload: () => Promise<void>; onStarted: () => void; onSkip: () => void }) {
  const lp = useAsync(() => local().localProfiles(), []);
  const remote = useAsync(() => local().setupRemoteProfiles(), []);
  const [rows, setRows] = useState<Row[] | null>(null);
  const [choice, setChoice] = useState<Choices | null>(null);
  const a = useAction();
  const [results, setResults] = useState<SetupItemResult[] | null>(null);
  const [queuedAdds, setQueuedAdds] = useState(0);
  // only browsers that were found here are offered
  const found = FAMILIES.filter((f) => (lp.data ?? []).some((p) => p.family === f));
  useEffect(() => {
    if (!lp.data || remote.loading || choice) return;
    const c: Choices = {};
    for (const r of remote.data ?? []) {
      if (lp.data.some((p) => p.logical_id === r.id)) continue;
      const fams = familiesOf(r).filter((f) => found.includes(f));
      // a profile of its own is chosen beforehand: Start works at once and nothing here is replaced
      const adds = fams.filter((f) => !SINGLE_PROFILE.includes(f));
      const own = adds.find((f) => f === r.browser) ?? adds[0];
      c[r.id] = own ? "add:" + own : "no";
    }
    setChoice(c);
  }, [lp.data, remote.loading]);
  useEffect(() => {
    if (!lp.data || remote.loading || rows) return;
    const hasRemote = (remote.data ?? []).length > 0;
    setRows(lp.data.filter(usableHere).map((p) => ({ p, on: !hasRemote, name: p.name === "default-release" || p.name === "default" ? "Main profile" : p.name })));
  }, [lp.data, remote.loading]);
  if ((lp.loading && !lp.data) || remote.loading || !rows || !choice) {
    if (lp.error) return <ErrorBox error={lp.error} retry={lp.reload} what="Could not list your browser profiles" />;
    return <Loading what="Looking for browser profiles…" />;
  }
  const upd = (path: string, f: Partial<Row>) => setRows(rows.map((r) => (r.p.path === path ? { ...r, ...f } : r)));
  const remoteList = remote.data ?? [];
  const nameOf = (id: string) => remoteList.find((x) => x.id === id)?.name ?? id;
  const into = Object.entries(choice)
    .filter(([, v]) => v.startsWith("into:"))
    .map(([id, v]) => ({ id, path: v.slice(5) }));
  const addKeys = Object.entries(choice).filter(([, v]) => v.startsWith("add:"));
  const own = rows.filter((r) => !into.some((i) => i.path === r.p.path));
  const chosen = own.filter((r) => r.on);
  const twice = new Set(into.map((i) => i.path)).size !== into.length;
  const valid = !twice && chosen.length + into.length + addKeys.length > 0 && chosen.every((r) => r.name.trim().length > 0);
  const wanted = browsersInUse(remoteList);
  const missing = wanted.filter((f) => !found.includes(f));
  const run = async (only?: SetupItemResult[]) => {
    const retry = !!only;
    const failed = new Set((only ?? []).map((x) => x.path));
    const items: SetupItem[] = [
      ...chosen.map((r): SetupItem => ({ path: r.p.path, mode: "new", name: r.name.trim() })),
      ...into.map((i): SetupItem => ({ path: i.path, mode: "existing", to: i.id })),
    ].filter((x) => !retry || failed.has(x.path));
    const res = await a.run(async (onP) => {
      // 1. profiles already on this computer (link + first sync)
      const linked = items.length ? (await local().setupSync(items, (j) => onP(j.progress))).items : [];
      // 2. synced profiles brought here as profiles of their own. These go to the agent's queue and run in the
      // background, so the walkthrough does not wait for them: the list above shows each one's progress.
      if (!retry) for (const [id, v] of addKeys) enqueueAdd(id, nameOf(id), v.slice(4) as Family);
      return { linked };
    });
    if (res) {
      setResults(res.linked);
      if (!retry) setQueuedAdds(addKeys.length);
      await reload();
      if (res.linked.every((x) => x.ok)) onStarted();
    }
  };
  const failedItems = (results ?? []).filter((x) => !x.ok);
  return (
    <>
      <h2>Choose what to sync</h2>
      <SameName />
      {remoteList.length > 0 && (
        <>
          <p>These are synced from your other computers. Passwords, logins and cookies are never synced, so you sign in to sites again, and once to your password manager add-on.</p>
          <div data-testid="setup-remote" class="stack">
            {remoteList.map((x) => {
              if (!(x.id in choice))
                return (
                  <p key={x.id}>
                    <strong>{x.name}</strong>: <span class="muted">already here</span>
                  </p>
                );
              const fams = familiesOf(x).filter((f) => found.includes(f));
              const targets = rows.filter((r) => fams.includes(r.p.family));
              const opt = (value: string, label: string, hint?: string) => (
                <label class="row check" key={value}>
                  <input type="radio" name={"sync-" + x.id} checked={choice[x.id] === value} disabled={a.busy} onChange={() => setChoice({ ...choice, [x.id]: value })} />
                  <span>
                    {label}
                    {hint && <span class="muted small"> {hint}</span>}
                  </span>
                </label>
              );
              return (
                <fieldset key={x.id} class="choose">
                  <legend>{x.name}</legend>
                  {targets.map((r) =>
                    opt(
                      "into:" + r.p.path,
                      `Put it into the ${familyName(r.p.family)} I use here` + (targets.filter((t) => t.p.family === r.p.family).length > 1 ? ` (${r.p.name})` : ""),
                      `What ${familyName(r.p.family)} has now is saved as a backup first. Close ${familyName(r.p.family)} first.`,
                    ),
                  )}
                  {fams.filter((f) => !SINGLE_PROFILE.includes(f)).map((f) => opt("add:" + f, `Add it as a separate ${familyName(f)} profile`))}
                  {opt("no", "Not on this computer")}
                </fieldset>
              );
            })}
          </div>
          {missing.map((f) => (
            <p class="muted small" key={f} data-testid="browser-missing">
              {familyName(f)} was not found on this computer. Install it and open it once, then it appears here.
            </p>
          ))}
          {twice && <Banner level="warn" title="One browser profile can take only one synced profile" />}
        </>
      )}
      {found.some(isChromiumBrowser) && <p class="muted small" data-testid="chromium-not-yet">{CHROMIUM_NOT_YET}</p>}
      {(remoteList.length === 0 || own.length > 0) && (
        <p>
          {remoteList.length > 0
            ? "Also sync something that is only on this computer:"
            : "Pick the browser profiles on this computer that foxsync should keep in sync. Profile groups appear under their group name. Saved passwords and cookies are never uploaded, nor is a password manager add-on's data: sign in to it once on each computer."}
        </p>
      )}
      {rows.length === 0 && remoteList.length === 0 ? (
        <Banner level="info" title="No browser profiles found">
          foxsync looked for Firefox (including Flatpak and Snap), Waterfox, Chromium, Chrome, Brave, Vivaldi, Edge, Opera and Opera GX. Start the browser once so it creates a profile, then look again.
          <p style="margin-top:8px">
            <button class="btn" onClick={() => (setRows(null), setChoice(null), lp.reload())}>
              Look again
            </button>
          </p>
        </Banner>
      ) : (
        <ul class="plist">
          {own.map((r) => (
            <li key={r.p.path} class={r.on ? "on" : ""}>
              <label class="row check">
                <input type="checkbox" checked={r.on} disabled={a.busy} onChange={(e) => upd(r.p.path, { on: (e.target as HTMLInputElement).checked })} aria-label={`Sync ${r.p.name}`} />
                <strong>{r.p.name}</strong> <Chip family={r.p.family} /> {r.p.group && <Pill level="neutral" title={`Profile group ${r.p.group}`}>Group</Pill>}
                {r.p.in_use && <Pill level="info">Open now</Pill>}
              </label>
              {r.on && (
                <label class="field opts">
                  Name in foxsync
                  <input class="input" value={r.name} maxLength={100} disabled={a.busy} onInput={(e) => upd(r.p.path, { name: (e.target as HTMLInputElement).value })} />
                </label>
              )}
              <details class="muted small">
                <summary>Details</summary>
                <span class="mono wrapany">{r.p.path}</span>
              </details>
            </li>
          ))}
        </ul>
      )}
      <ProgressLines lines={a.progress} />
      {a.error && <ErrorBox error={a.error} what="Could not start syncing" />}
      {queuedAdds > 0 && (
        <p class="muted small" data-testid="setup-queued">
          {queuedAdds === 1 ? "1 profile is being added" : `${queuedAdds} profiles are being added`} in the background. You can carry on; the list at the top shows how far each one is.
        </p>
      )}
      {results && (
        <div class="stack">
          {failedItems.length > 0 && <h3>{failedItems.length === 1 ? "1 profile could not be added" : `${failedItems.length} profiles could not be added`}</h3>}
          {results.map((x) => (
            <Banner key={x.path} level={x.ok ? "ok" : "bad"} title={`${folderName(x.path)}: ${x.ok ? "synced" : "not synced"}`}>
              {x.ok ? x.detail ?? "Uploaded." : x.code === "in_use" ? `${x.error} Close the browser and try again.` : x.error}
            </Banner>
          ))}
        </div>
      )}
      <div class="row">
        {failedItems.length > 0 ? (
          <>
            <button class="btn primary big" disabled={a.busy} onClick={() => run(failedItems)}>
              {a.busy && <Spinner />} Try again
            </button>
            <button class="btn" disabled={a.busy} onClick={onStarted}>
              Continue anyway
            </button>
          </>
        ) : (
          <button class="btn primary big" disabled={!valid || a.busy} onClick={() => run()}>
            {a.busy && <Spinner />} Start syncing
          </button>
        )}
        <button class="btn" disabled={a.busy} onClick={onSkip} title="You can sync profiles later under This computer">
          Skip for now
        </button>
      </div>
      {!valid && !a.busy && failedItems.length === 0 && <p class="muted small">Choose at least one profile, or Skip for now.</p>}
    </>
  );
}

/** The browsers the synced profiles were made with. */
function browsersInUse(list: { browser?: string }[]): Family[] {
  return FAMILIES.filter((f) => list.some((p) => p.browser === f));
}

/** Another computer of the account has the same name: offer "name 2", so that the two can be told apart. */
function SameName() {
  const q = useAsync(async () => {
    const [st, ov] = await Promise.all([local().status(), local().overview()]);
    const live = ov.devices.filter((d) => !d.revoked_at);
    const me = live.find((d) => d.id === st.device_id);
    if (!me || !live.some((d) => d.id !== me.id && d.name === me.name)) return null;
    let n = 2;
    while (live.some((d) => d.name === `${me.name} ${n}`)) n++;
    return { id: me.id, name: me.name, next: `${me.name} ${n}` };
  }, []);
  const [name, setName] = useState<string | null>(null);
  const a = useAction();
  if (!q.data) return null;
  const d = q.data;
  const value = name ?? d.next;
  const save = async () => {
    if (await a.run(async () => (await local().renameDevice(d.id, value.trim()), true))) q.reload();
  };
  return (
    <Banner level="info" title={`Another computer of yours is also called ${d.name}`}>
      <label class="field">
        Name of this computer
        <input class="input" value={value} maxLength={64} data-testid="same-name" onInput={(e) => setName((e.target as HTMLInputElement).value)} />
      </label>
      {a.error && <ErrorBox error={a.error} what="Could not rename this computer" />}
      <p style="margin-top:8px">
        <button class="btn" disabled={a.busy || !value.trim()} onClick={save}>
          {a.busy && <Spinner />} Save name
        </button>
      </p>
    </Banner>
  );
}

// ---- 4. done ----

function DoneStep({ onFinished, server }: { onFinished: () => void; server: string }) {
  const a = useAction();
  const status = useAsync(async () => local().status(), []);
  const failed = useQueue().filter((i) => i.state === "failed").length;
  const other = safeApproveUrl(server + "/app/#/devices", server);
  const finish = async () => {
    await a.run(() => local().setupFinish());
    onFinished();
  };
  return (
    <>
      <h2>{failed ? "Almost done" : "You're all set"}</h2>
      {failed > 0 && <p data-testid="almost-done">{failed === 1 ? "One profile still needs you" : `${failed} profiles still need you`} (see above).</p>}
      <SignInQuestion status={status.data} reload={status.reload} />
      <p>foxsync now runs in the background and keeps your profiles in sync.</p>
      <ul class="how">
        <li>
          Look for the <strong>fox icon in your system tray</strong>: it shows the sync status, and lets you open foxsync, sync now or pause.
        </li>
        <li>
          No tray icon? Open <strong>foxsync</strong> from your application menu any time.
        </li>
      </ul>
      <p>To sync another computer, install foxsync there too.</p>
      {a.error && <ErrorBox error={a.error} />}
      <div class="row">
        <button class="btn primary big" disabled={a.busy} onClick={finish}>
          Open foxsync
        </button>
        {other && (
          <a class="btn" href={other} target="_blank" rel="noopener noreferrer">
            How to add another computer
          </a>
        )}
      </div>
    </>
  );
}
