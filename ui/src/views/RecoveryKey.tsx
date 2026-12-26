import { useEffect, useRef, useState } from "preact/hooks";
import { isLocal, local, toast, useRoute } from "../store";
import type { RecoveryKeyInfo } from "../types";
import { Banner, CopyButton, ErrorBox, Spinner, useAction } from "../ui";
import { KeyId } from "./Account";

// Entering and showing a recovery key (DESIGN section 92). Local app only: the website never takes or shows a key.

/** Where a recovery key is entered: a link in the app, the way there in words on the website. */
export function EnterKeyHint() {
  return isLocal() ? <a href="#/account?enter=key">Enter recovery key</a> : <>open foxsync on that computer, go to Account and choose Enter recovery key</>;
}

/** The recovery key field with its checks: the walkthrough's key step and the Account page. */
export function RecoveryKeyField({ onDone, focus }: { onDone: () => void; focus?: boolean }) {
  const [rk, setRk] = useState("");
  const a = useAction();
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (focus) input.current?.focus();
  }, []);
  const unlock = async () => {
    const ok = await a.run(async () => {
      await local().setupUnlock(rk.trim());
      return true;
    });
    if (ok) {
      onDone();
    }
  };
  return (
    <>
      <label class="field">
        Recovery key (starts with fsrk1)
        <input
          ref={input}
          class="input mono"
          value={rk}
          spellcheck={false}
          autocomplete="off"
          placeholder="fsrk1…"
          data-testid="recovery-input"
          onInput={(e) => setRk((e.target as HTMLInputElement).value)}
          onKeyDown={(e) => e.key === "Enter" && rk.trim() && !a.busy && unlock()}
        />
      </label>
      <p class="muted small">Dashes, spaces and capital letters do not matter.</p>
      {a.error && <ErrorBox error={a.error} what="That recovery key did not work" />}
      <div class="row">
        <button class="btn primary" disabled={a.busy || !rk.trim()} onClick={unlock}>
          {a.busy && <Spinner />} Unlock
        </button>
      </div>
    </>
  );
}

/** Account page: enter a recovery key on a computer that is already set up. "?enter=key" opens the field. */
export function EnterRecoveryKey({ onDone }: { onDone: () => void }) {
  const asked = useRoute().query.get("enter") === "key";
  const [open, setOpen] = useState(asked);
  const card = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!asked) return;
    setOpen(true);
    card.current?.scrollIntoView({ block: "center" });
  }, [asked]);
  return (
    <div class="card pad" style="margin-top:12px" data-testid="enter-recovery" ref={card}>
      <h3 style="margin-top:0">Add a key with its recovery key</h3>
      {open ? (
        <RecoveryKeyField
          focus
          onDone={() => {
            toast("Recovery key accepted. This computer has that key now.");
            setOpen(false);
            onDone();
          }}
        />
      ) : (
        <>
          <p class="muted">Is a profile locked here, and you saved the recovery key for it? Enter it on this computer.</p>
          <button class="btn" onClick={() => setOpen(true)}>
            Enter recovery key
          </button>
        </>
      )}
    </div>
  );
}

/** Local mode only: the remote web app never has a key. Confirm, then show the keys with Copy / Save / Hide. */
export function ShowRecoveryKey() {
  const [step, setStep] = useState<"closed" | "confirm" | "shown">("closed");
  const [keys, setKeys] = useState<RecoveryKeyInfo[]>([]);
  const a = useAction();
  const hide = () => {
    setStep("closed");
    setKeys([]);
  };
  const reveal = async () => {
    const r = await a.run(() => local().recoveryKeys());
    if (r) {
      setKeys(r);
      setStep("shown");
    }
  };
  const save = () => {
    const text = keys.map((k) => `${k.primary ? "Primary key" : "Key"} ${k.key_id}\n${k.key}\n`).join("\n");
    const blob = new Blob(["foxsync recovery key\n\n" + text + "\nKeep this file somewhere safe and private (a password manager). Anyone with it and access to your account data can read your synced browser data.\n"], { type: "text/plain" });
    const url = URL.createObjectURL(blob);
    const el = document.createElement("a");
    el.href = url;
    el.download = "foxsync-recovery-key.txt";
    el.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };
  return (
    <div class="card pad" style="margin-top:12px" data-testid="show-recovery">
      <h3 style="margin-top:0">Recovery key</h3>
      {step === "closed" && (
        <>
          <p class="muted">Lost your recovery key? This computer still holds the encryption key, so it can show it again.</p>
          <button class="btn" onClick={() => setStep("confirm")}>
            Show recovery key
          </button>
        </>
      )}
      {step === "confirm" && (
        <>
          <Banner level="warn" title="Anyone with this key and access to your account data can read your profiles">
            Treat it like a master password and store it in a password manager. Make sure nobody is looking at your screen.
          </Banner>
          {a.error && <ErrorBox error={a.error} />}
          <div class="row" style="margin-top:var(--s3)">
            <button class="btn" onClick={hide} disabled={a.busy}>
              Cancel
            </button>
            <button class="btn primary" onClick={reveal} disabled={a.busy}>
              {a.busy && <Spinner />} I understand, show the key
            </button>
          </div>
        </>
      )}
      {step === "shown" && (
        <>
          {keys.map((k) => (
            <div key={k.key_id} style="margin-bottom:12px">
              <div class="muted small">
                {k.primary ? "Primary key" : "Key"} <KeyId id={k.key_id} />
              </div>
              <div class="keybox mono" data-testid="shown-recovery-key" aria-label={`Recovery key ${k.key_id}`}>
                {k.key}
              </div>
              <div class="row" style="margin-top:var(--s2)">
                <CopyButton text={k.key} size="" />
              </div>
            </div>
          ))}
          <div class="row">
            <button class="btn" onClick={save}>
              Save as a file
            </button>
            <button class="btn primary" onClick={hide}>
              Hide
            </button>
          </div>
        </>
      )}
    </div>
  );
}
