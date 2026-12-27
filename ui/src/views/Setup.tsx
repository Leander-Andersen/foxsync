import { useEffect, useRef, useState } from "preact/hooks";
import { ENROLL_CODE_MINUTES, familyName } from "../format";
import { local, useAsync } from "../store";
import { enqueueAdd } from "../queue";
import type { Family, LocalProfile, SetupItem, SetupItemResult, SetupState } from "../types";
import { FAMILIES, GECKO_FAMILIES, familiesOf } from "../types";
import { Banner, Chip, CopyButton, ErrorBox, HoldButton, IconCheck, IconFox, Loading, Pill, ProgressLines, Spinner, useAction } from "../ui";
import { DiagGate } from "./Diagnostics";
import { KeyOfferForm } from "./KeyConfirm";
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
      body = <DoneStep onFinished={onFinished} />;
  }
  // asked once, when the computer is connected and unlocked, before the profiles (DESIGN section 101)
  body = <DiagGate on={stage === "profiles" || stage === "done"}>{body}</DiagGate>;
  return (
    <div class="wizard">
      <div class="wizard-head">
        <IconFox class="wizard-logo" />
        <div>
          <h1>Set up foxsync</h1>
          <p class="muted">A few steps and your browser profiles sync between your computers. No terminal needed.</p>
        </div>
      </div>
      <ol class="steps" aria-label="Setup progress">
        {STEPS.map((s, i) => (
          <li key={s} aria-current={i === idx ? "step" : undefined} class={i < idx ? "done" : i === idx ? "cur" : ""}>
            <span class="n">{i < idx ? <IconCheck /> : i + 1}</span> {s}
          </li>
        ))}
      </ol>
      <div class="card pad stack wizard-body" data-step={stage || "done"}>
        {body}
      </div>
    </div>
  );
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
      <p>Enter the address you were given, for example <code>https://foxsync.example.com</code>.</p>
      <label class="field">
        Server address
        <input
          class="input mono"
          value={server}
          autofocus
          spellcheck={false}
          placeholder="https://foxsync.example.com"
          onInput={(e) => setServer((e.target as HTMLInputElement).value)}
          onKeyDown={(e) => e.key === "Enter" && server.trim() && !a.busy && go()}
        />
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
        The profiles linked on this computer belong to {ob.old_account ? `the account "${ob.old_account}"` : "another account"}. Nothing syncs until you choose.
      </Banner>
      {a.error && <ErrorBox error={a.error} />}
      <div class="choices">
        <section class="choice">
          <h3>Use the right account</h3>
          <p class="muted small">
            Get a new code and approve it while signed in to {ob.old_account ? `"${ob.old_account}"` : "the account of these profiles"}. The other account still lists this computer: remove it there under Devices.
          </p>
          <div class="row">
            <button class="btn primary" data-testid="account-again" disabled={a.busy} onClick={() => call(() => local().setupAgain())}>
              Connect again
            </button>
          </div>
        </section>
        <section class="choice">
          <h3>Go on with "{now}"</h3>
          <p class="muted small">The profiles of the other account are unlinked from this computer. Their browser data stays here untouched, and they stay in that account.</p>
          <div class="row">
            <HoldButton label={`Unlink and go on with "${now}"`} busyLabel="Unlinking…" onDone={() => void call(() => local().setupUseAccount())} />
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
        <h2>{ob.blocked ? "This computer is blocked" : ob.state === "denied" ? "The request was denied" : ob.state === "expired" ? "The code expired" : "Something went wrong"}</h2>
        <Banner level={ob.state === "error" ? "bad" : "warn"} title={ob.message ?? "Enrollment did not finish."}>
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
      {ob.fingerprint && (
        <p class="muted small">
          This computer's key fingerprint: <code>{ob.fingerprint}</code>
        </p>
      )}
      {otherAddress}
    </>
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
              On your other computer, open <strong>foxsync</strong> (the fox icon in the system tray, or the application menu).
            </li>
            <li>
              Go to <strong>Devices</strong> and choose <strong>Share key…</strong> next to <strong>{ob.device_name || st.device_name || "this computer"}</strong>.
            </li>
            <li>Type the fingerprint below to confirm it is really this computer.</li>
          </ol>
          <div class="bigcode" aria-label="Key fingerprint" data-testid="fingerprint">
            {ob.fingerprint ?? "…"}
          </div>
          {(ob.pending_keys ?? []).length > 0 ? (
            <Banner level="warn" title="A key arrived. Check it before this computer uses it">
              <KeyOfferForm keys={ob.pending_keys ?? []} onDone={reload} />
            </Banner>
          ) : (
            <p class="muted small">
              <Spinner /> Waiting. This page continues by itself as soon as the key arrives.
            </p>
          )}
        </section>
      </div>
    </>
  );
}

function RecoveryStep({ st, reload }: { st: SetupState; reload: () => Promise<void> }) {
  const [ack, setAck] = useState(false);
  const a = useAction();
  const key = st.recovery_key ?? "";
  const save = () => {
    const blob = new Blob(["foxsync recovery key\n\n" + key + "\n\nKeep this file somewhere safe and private. Anyone with it can read your synced browser data.\n"], { type: "text/plain" });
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
      <p class="muted small">Store it in your password manager or print it. Do not keep it only on this computer.</p>
      <label class="row check">
        <input type="checkbox" checked={ack} onChange={(e) => setAck((e.target as HTMLInputElement).checked)} /> I have saved my recovery key somewhere safe
      </label>
      {a.error && <ErrorBox error={a.error} />}
      <div class="row">
        <button class="btn primary big" disabled={!ack || a.busy} onClick={confirm}>
          {a.busy && <Spinner />} I've saved it, continue
        </button>
      </div>
    </>
  );
}

// ---- 3. profiles ----

interface Row {
  p: LocalProfile;
  on: boolean;
  mode: "new" | "existing";
  name: string;
  to: string;
}

function ProfilesStep({ reload, onStarted, onSkip }: { reload: () => Promise<void>; onStarted: () => void; onSkip: () => void }) {
  const lp = useAsync(() => local().localProfiles(), []);
  const remote = useAsync(() => local().setupRemoteProfiles(), []);
  const [rows, setRows] = useState<Row[] | null>(null);
  // synced profiles of the account to bring to this computer: "<id>/<family>" -> chosen
  const [adds, setAdds] = useState<Record<string, boolean> | null>(null);
  const a = useAction();
  const [results, setResults] = useState<SetupItemResult[] | null>(null);
  const [queuedAdds, setQueuedAdds] = useState(0);
  useEffect(() => {
    if (!lp.data || remote.loading || adds) return;
    // a new computer of an account: offer every synced profile in each browser installed here (both when none is found)
    const fams = FAMILIES.filter((f) => lp.data!.some((p) => p.family === f));
    const want = fams.length ? fams : GECKO_FAMILIES;
    const linked = new Set(lp.data.filter((p) => p.logical_id).map((p) => p.logical_id + "/" + p.family));
    // ticked by default only when this computer has no profile with data of its own (a fresh computer, or only new empty
    // profiles): otherwise the owner is more likely to join one of those
    const fresh = !lp.data.some((p) => p.exists && !p.empty && !p.legacy && !p.logical_id);
    const m: Record<string, boolean> = {};
    for (const r of remote.data ?? []) for (const f of want) if (!linked.has(r.id + "/" + f)) m[r.id + "/" + f] = fresh;
    setAdds(m);
  }, [lp.data, remote.loading]);
  useEffect(() => {
    if (!lp.data || remote.loading || rows) return;
    const hasRemote = (remote.data ?? []).length > 0;
    const usable = lp.data.filter((p) => p.exists && !p.empty && !p.legacy && !p.logical_id);
    setRows(
      usable.map((p) => ({
        p,
        on: !hasRemote,
        mode: "new",
        name: p.name === "default-release" || p.name === "default" ? "Main profile" : p.name,
        to: remote.data?.[0]?.id ?? "",
      })),
    );
  }, [lp.data, remote.loading]);
  if ((lp.loading && !lp.data) || remote.loading || !rows || !adds) {
    if (lp.error) return <ErrorBox error={lp.error} retry={lp.reload} what="Could not list your browser profiles" />;
    return <Loading what="Looking for browser profiles…" />;
  }
  const upd = (i: number, f: Partial<Row>) => setRows(rows.map((r, j) => (j === i ? { ...r, ...f } : r)));
  const chosen = rows.filter((r) => r.on);
  const remoteList = remote.data ?? [];
  const addKeys = Object.keys(adds).filter((k) => adds[k]);
  const valid = (chosen.length > 0 || addKeys.length > 0) && chosen.every((r) => (r.mode === "new" ? r.name.trim().length > 0 : !!r.to));
  const nameOf = (id: string) => remoteList.find((x) => x.id === id)?.name ?? id;
  const run = async (only?: SetupItemResult[]) => {
    const retry = !!only;
    const failed = new Set((only ?? []).map((x) => x.path));
    const items: SetupItem[] = chosen
      .filter((r) => !retry || failed.has(r.p.path))
      .map((r) => (r.mode === "new" ? { path: r.p.path, mode: "new", name: r.name.trim() } : { path: r.p.path, mode: "existing", to: r.to }));
    // a local profile that joins a synced profile already brings it to that browser
    const joined = new Set(chosen.filter((r) => r.mode === "existing").map((r) => r.to + "/" + r.p.family));
    const todo = (retry ? [] : addKeys).filter((k) => !joined.has(k));
    const res = await a.run(async (onP) => {
      // 1. profiles already on this computer (link + first sync)
      const linked = items.length ? (await local().setupSync(items, (j) => onP(j.progress))).items : [];
      // 2. synced profiles brought here: a new, linked profile in each chosen browser, filled from the server. These
      // go to the agent's queue and run in the background, so the walkthrough does not wait for them: the list above
      // shows each one's progress, and a failed one can be tried again there.
      for (const k of todo) {
        const [id, family] = k.split("/") as [string, Family];
        enqueueAdd(id, nameOf(id), family);
      }
      return { linked };
    });
    if (res) {
      setResults(res.linked);
      setQueuedAdds(todo.length);
      await reload();
      if (res.linked.every((x) => x.ok)) onStarted();
    }
  };
  const failedItems = (results ?? []).filter((x) => !x.ok);
  return (
    <>
      <h2>Choose what to sync</h2>
      {remoteList.length > 0 && (
        <>
          <h3>Your synced profiles</h3>
          <p>
            These are synced from your other computers. Each one you tick is created here as a new profile in that browser, filled with everything foxsync syncs, and kept in sync from now on. Passwords, logins and
            cookies are never synced, so you sign in to sites again, and once to your password manager add-on.
          </p>
          <ul class="plist" data-testid="setup-remote">
            {remoteList.map((x) => (
              <li key={x.id} class={FAMILIES.some((f) => adds[x.id + "/" + f]) ? "on" : ""}>
                <strong>{x.name}</strong>
                <div class="row opts">
                  {familiesOf(x).map((f) => {
                    const k = x.id + "/" + f;
                    const here = !(k in adds) && lp.data!.some((p) => p.logical_id === x.id && p.family === f);
                    return (
                      <label key={f} class="row check">
                        <input
                          type="checkbox"
                          checked={here || !!adds[k]}
                          disabled={here || a.busy}
                          onChange={(e) => setAdds({ ...adds, [k]: (e.target as HTMLInputElement).checked })}
                          aria-label={`Add ${x.name} to ${familyName(f)}`}
                        />
                        {familyName(f)}
                        {here && <span class="muted small">(already here)</span>}
                      </label>
                    );
                  })}
                </div>
              </li>
            ))}
          </ul>
          <h3>Profiles already on this computer</h3>
        </>
      )}
      <p>
        {remoteList.length > 0
          ? "Tick a profile here only to keep its own data: as a new synced profile, or merged into one of the synced profiles above (its files are then replaced by the synced copy)."
          : "Pick the browser profiles on this computer that foxsync should keep in sync. Profile groups appear under their group name. Saved passwords and cookies are never uploaded, nor is a password manager add-on's data: sign in to it once on each computer."}
      </p>
      {rows.length === 0 && remoteList.length > 0 ? (
        <p class="muted small">No other profiles with data were found here.</p>
      ) : rows.length === 0 ? (
        <Banner level="info" title="No browser profiles found">
          foxsync looked for Firefox (including Flatpak and Snap), Waterfox, Chromium, Chrome, Brave, Vivaldi and Edge. Start the browser once so it creates a profile, then rescan.
          <div style="margin-top:8px">
            <button class="btn" onClick={() => (setRows(null), lp.reload())}>
              Rescan
            </button>
          </div>
        </Banner>
      ) : (
        <ul class="plist">
          {rows.map((r, i) => (
            <li key={r.p.path} class={r.on ? "on" : ""}>
              <label class="row check">
                <input type="checkbox" checked={r.on} disabled={a.busy} onChange={(e) => upd(i, { on: (e.target as HTMLInputElement).checked })} aria-label={`Sync ${r.p.name}`} />
                <strong>{r.p.name}</strong> <Chip family={r.p.family} /> {r.p.group && <Pill level="neutral" title={`Profile group ${r.p.group}`}>Group</Pill>}
                {r.p.in_use && <Pill level="info">Open now</Pill>}
              </label>
              <div class="muted small mono">{r.p.path}</div>
              {r.on && (
                <div class="row opts">
                  {remoteList.length > 0 && (
                    <select class="input" value={r.mode} disabled={a.busy} onChange={(e) => upd(i, { mode: (e.target as HTMLSelectElement).value as Row["mode"] })} aria-label="How to sync this profile">
                      <option value="new">Add as a new synced profile</option>
                      <option value="existing">Join a synced profile from my other computer</option>
                    </select>
                  )}
                  {r.mode === "new" ? (
                    <input class="input" value={r.name} maxLength={100} disabled={a.busy} aria-label="Name of the synced profile" onInput={(e) => upd(i, { name: (e.target as HTMLInputElement).value })} />
                  ) : (
                    <select class="input" value={r.to} disabled={a.busy} aria-label="Synced profile to join" onChange={(e) => upd(i, { to: (e.target as HTMLSelectElement).value })}>
                      {remoteList.map((x) => (
                        <option key={x.id} value={x.id}>
                          {x.name}
                        </option>
                      ))}
                    </select>
                  )}
                </div>
              )}
              {r.on && r.mode === "existing" && (
                <div class="muted small">The profile's files here are replaced by the synced copy. A backup of the old files is taken first. Close {familyName(r.p.family)} first.</div>
              )}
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
          {results.map((x) => (
            <Banner key={x.path} level={x.ok ? "ok" : "bad"} title={`${x.path.split("/").pop()}: ${x.ok ? "synced" : "not synced"}`}>
              {x.ok ? x.detail ?? "Uploaded." : x.code === "in_use" ? `${x.error} Close the browser and try again.` : x.error}
            </Banner>
          ))}
        </div>
      )}
      <div class="row">
        {failedItems.length > 0 ? (
          <>
            <button class="btn primary big" disabled={a.busy} onClick={() => run(failedItems)}>
              {a.busy && <Spinner />} Try the failed ones again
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
        <button class="btn" disabled={a.busy} onClick={onSkip} title="You can link profiles later under This computer">
          Skip for now
        </button>
      </div>
    </>
  );
}

// ---- 4. done ----

function DoneStep({ onFinished }: { onFinished: () => void }) {
  const a = useAction();
  const finish = async () => {
    await a.run(() => local().setupFinish());
    onFinished();
  };
  return (
    <>
      <h2>You're all set</h2>
      <p>foxsync now runs quietly in the background and keeps your profiles in sync.</p>
      <ul class="how">
        <li>
          Look for the <strong>fox icon in your system tray</strong>: it shows the sync status, and lets you open foxsync, sync now or pause.
        </li>
        <li>
          No tray icon? Open <strong>foxsync</strong> from your application menu any time.
        </li>
      </ul>
      {a.error && <ErrorBox error={a.error} />}
      <div class="row">
        <button class="btn primary big" disabled={a.busy} onClick={finish}>
          Open foxsync
        </button>
      </div>
    </>
  );
}
