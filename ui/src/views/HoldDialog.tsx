import type { ComponentChildren } from "preact";
import { useState } from "preact/hooks";
import { Dialog, ErrorBox, HoldButton, Spinner } from "../ui";

/** A confirmation of a sensitive action: the button has to be held. After a failure it can be held again. */
export function HoldDialog({ title, label, busyLabel, children, onConfirm, onClose, ready = true }: { title: string; label: string; busyLabel?: string; children: ComponentChildren; onConfirm: () => Promise<void>; onClose: () => void; ready?: boolean }) {
  const [busy, setBusy] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [err, setErr] = useState<Error | null>(null);
  const run = async () => {
    setBusy(true);
    setErr(null);
    try {
      await onConfirm();
      onClose();
    } catch (e) {
      setErr(e as Error);
      setBusy(false);
      setAttempt((n) => n + 1);
    }
  };
  return (
    <Dialog
      title={title}
      onClose={() => !busy && onClose()}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={busy}>
            Cancel
          </button>
          {busy && <Spinner />}
          {ready ? (
            <HoldButton key={attempt} label={label} busyLabel={busyLabel ?? "Working…"} onDone={() => void run()} />
          ) : (
            <button class="btn" disabled>
              {label}
            </button>
          )}
        </>
      }
    >
      <div class="stack">
        {children}
        {err && <ErrorBox error={err} />}
      </div>
    </Dialog>
  );
}
