import { useEffect, useState } from "preact/hooks";
import { local, refresh, toast, useAsync } from "../store";
import type { PendingKey } from "../types";
import { Banner, ErrorBox, Spinner, useAction } from "../ui";

/**
 * Key pinning (DESIGN section 31), local app only. The server offered this computer an encryption key that no key it already
 * trusts vouches for, so it is NOT used. The owner compares the key check code with the computer that shared the key (Devices,
 * Share key shows it there) and types the code shown THERE: a code that does not match confirms nothing.
 */
export function KeyOfferForm({ keys, onDone }: { keys: PendingKey[]; onDone?: () => void }) {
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
      <p>
        {first
          ? "This computer has no encryption key yet. Another computer of your account shared one. Before this computer uses it, check that the code below is exactly the one that computer shows."
          : "A key this computer has not seen before was offered by the server. It is not used. If you did not just share a key from another of your computers, do not confirm it: the server may have made the key itself."}
      </p>
      <ul class="small">
        {keys.map((k) => (
          <li key={k.key_id}>
            Key <code>{k.key_id.slice(-8)}</code>, check code on this computer: <code data-testid="offer-code">{k.code}</code>
          </li>
        ))}
      </ul>
      <p class="small">
        On the other computer open <strong>Devices</strong>, choose <strong>Share key…</strong> and look at the <em>key check code</em> it shows (command line: <code>foxsync key codes</code>). Type that code here.
      </p>
      <label class="field">
        Check code shown on the other computer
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
      {a.error && <ErrorBox error={a.error} what="That code did not confirm the key" />}
      <div class="row" style="margin-top:8px">
        <button class="btn primary" disabled={a.busy || !code.trim()} onClick={confirm} data-testid="offer-confirm">
          {a.busy && <Spinner />} The codes match: trust this key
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
      <Banner level="warn" title="An unconfirmed encryption key was offered by the server">
        <KeyOfferForm keys={list.map((k) => ({ key_id: k.key_id, code: k.code }))} onDone={() => q.reload()} />
      </Banner>
    </div>
  );
}
