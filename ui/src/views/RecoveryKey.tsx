import { useState } from "preact/hooks";
import { local } from "../store";
import type { RecoveryKeyInfo } from "../types";
import { Banner, CopyButton, ErrorBox, Spinner, useAction } from "../ui";
import { KeyId } from "./Account";

// Showing a recovery key (DESIGN section 92). Local app only: the website never shows a key.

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
