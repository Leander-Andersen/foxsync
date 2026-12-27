import { useEffect, useState } from "preact/hooks";
import { local, refresh, toast, useAsync } from "../store";
import type { PendingKey } from "../types";
import { Banner, ErrorBox, Spinner, useAction } from "../ui";

/**
 * Key pinning (DESIGN section 31), local app only. The server offered this computer an encryption key that no key it already
 * trusts vouches for, so it is NOT used. The owner compares the key check code with the computer that shared the key (Devices,
 * Share key shows it there) and types the code shown THERE: a code that does not match confirms nothing.
 */
export function KeyOfferForm({ keys, onDone, computer }: { keys: PendingKey[]; onDone?: () => void; computer?: string }) {
  const [code, setCode] = useState("");
  const a = useAction();
  const confirm = async () => {
    const r = await a.run(() => local().confirmKey(code.trim()));
    if (r) {
      toast("The key was confirmed. This computer trusts it now.");
      setCode("");
      await refresh();
      onDone?.();
    }
  };
  const first = keys.some((k) => k.first);
  return (
    <div data-testid="key-offer">
      {!first && (
        <p>
          The server offered this computer a key it has not seen before. It is not used. If you did not just share a key from another of your computers, type nothing: the server may have made the key itself.
        </p>
      )}
      <p data-testid="offer-where">
        Look at <strong>Computers</strong> on your other computer. It shows a code of eight characters next to <strong>{computer ?? "this computer"}</strong>. Type it here.
      </p>
      <label class="field">
        Code shown on your other computer
        <input
          class="input mono"
          value={code}
          placeholder="XXXX-XXXX"
          spellcheck={false}
          autocomplete="off"
          data-testid="offer-input"
          onInput={(e) => setCode((e.target as HTMLInputElement).value)}
          onKeyDown={(e) => e.key === "Enter" && code.trim() && !a.busy && confirm()}
        />
      </label>
      {a.error && <ErrorBox error={a.error} what="That code is not right" />}
      <div class="row" style="margin-top:8px">
        <button class="btn primary" disabled={a.busy || !code.trim()} onClick={confirm} data-testid="offer-confirm">
          {a.busy && <Spinner />} Use this key
        </button>
      </div>
    </div>
  );
}

/** The notice shown above every page while the server offers an unconfirmed key. */
export function KeyOffers() {
  const q = useAsync(() => local().status(), []);
  useEffect(() => {
    const t = setInterval(() => document.visibilityState === "visible" && q.reload(), 20000);
    return () => clearInterval(t);
  }, []);
  const list = q.data?.pending_keys ?? [];
  if (!list.length) return null;
  return (
    <div style="margin-bottom:var(--s4)" data-testid="key-offers">
      <Banner level="warn" title="A key arrived from the server and is not used yet">
        <KeyOfferForm keys={list} onDone={() => q.reload()} />
      </Banner>
    </div>
  );
}
