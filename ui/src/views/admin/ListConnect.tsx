// The Cloudflare login list, connected from the page (DESIGN section 100): the steps for a token, the choice of the list,
// and what there is to say about the connection. The token is kept only in this form until "Connect".
import { useState } from "preact/hooks";
import type { Discovered, InvitesPage } from "../../adminapi/invites";
import { remote, toast } from "../../store";
import { Banner, ErrorBox, HoldButton, Spinner, Time, useAction } from "../../ui";
import { SettingsKeySetup } from "./SettingsKey";

const adm = () => remote().admin;
const NEW = "new";
const NEW_NAME = "foxsync-people";
/** Cloudflare's token page with the name and the one permission filled in ("teams" is Zero Trust). */
const TOKEN_PAGE =
  "https://dash.cloudflare.com/profile/api-tokens?permissionGroupKeys=" +
  encodeURIComponent(JSON.stringify([{ key: "teams", type: "edit" }])) +
  "&accountId=*&zoneId=all&name=" +
  encodeURIComponent("foxsync login list");
const DAY = 86_400_000;

type List = InvitesPage["list"];

function ConnectForm({ onDone, onClose }: { onDone: () => void; onClose: () => void }) {
  const [token, setToken] = useState("");
  const [account, setAccount] = useState("");
  const [found, setFound] = useState<Discovered | null>(null);
  const [chosen, setChosen] = useState("");
  const a = useAction();
  const look = (account_id: string) =>
    a.run(async () => {
      const r = await adm().listDiscover(token.trim(), account_id);
      setFound(r);
      setChosen("");
    });
  const connect = () =>
    a.run(async () => {
      const r = await adm().listConnect(token.trim(), found!.account_id!, chosen === NEW ? null : chosen);
      toast(
        `Connected to ${r.list_name}.` +
          (r.left_on_old_list ? ` ${r.left_on_old_list} ${r.left_on_old_list === 1 ? "address" : "addresses"} foxsync added stay on the list used before.` : "") +
          (r.remove_by_hand.length ? ` Remove by hand at Cloudflare from the list used before (their accounts are deleted): ${r.remove_by_hand.join(", ")}` : ""),
        false,
        r.remove_by_hand.length > 0,
      );
      onDone();
    });
  const changed = (v: string) => (setToken(v), setFound(null), setAccount(""));
  return (
    <form
      class="stack connect"
      aria-label="Connect Cloudflare"
      onSubmit={(e) => {
        e.preventDefault();
        if (found?.account_id) void (chosen && connect());
        else void look(account.trim());
      }}
    >
      <ol class="stack">
        <li>
          Open{" "}
          <a href={TOKEN_PAGE} target="_blank" rel="noopener">
            Cloudflare's token page
          </a>
          . It comes with one permission filled in: <strong>Account, Zero Trust, Edit</strong>. Add no other. (An empty page: Create Token, Custom token, and choose it yourself.)
        </li>
        <li>
          Under <strong>Account Resources</strong> include only your account.
        </li>
        <li>
          Under <strong>TTL</strong> give it an end date. Leave client IP filtering empty.
        </li>
        <li class="stack">
          <span>Create the token, copy it and paste it here.</span>
          <label class="field">
            Token
            <input class="input mono" type="password" value={token} autocomplete="off" spellcheck={false} onInput={(e) => changed((e.target as HTMLInputElement).value)} />
          </label>
        </li>
      </ol>
      {found && !found.account_id && found.accounts.length > 1 && (
        <label class="field">
          Account
          <select class="input" value={account} onChange={(e) => (setAccount((e.target as HTMLSelectElement).value), void look((e.target as HTMLSelectElement).value))}>
            <option value="">Choose…</option>
            {found.accounts.map((x) => (
              <option key={x.id} value={x.id}>
                {x.name}
              </option>
            ))}
          </select>
        </label>
      )}
      {found && !found.account_id && found.accounts.length === 0 && (
        <label class="field">
          Account id
          <input class="input mono" value={account} autocomplete="off" spellcheck={false} onInput={(e) => setAccount((e.target as HTMLInputElement).value)} />
          <span class="muted small">The token does not say which account it is for. The id is the long code after dash.cloudflare.com/ in the address of your dashboard.</span>
        </label>
      )}
      {found?.account_id && (
        <fieldset class="stack">
          <legend>The list of people</legend>
          {found.lists.map((l) => (
            <label class="row" key={l.id}>
              <input type="radio" name="list" checked={chosen === l.id} onChange={() => setChosen(l.id)} />
              <span class="wrapany">
                {l.name}
                {l.count !== null && <span class="muted small"> ({l.count} {l.count === 1 ? "entry" : "entries"})</span>}
              </span>
            </label>
          ))}
          {!found.lists.some((l) => l.name === NEW_NAME) && (
            <label class="row">
              <input type="radio" name="list" checked={chosen === NEW} onChange={() => setChosen(NEW)} />
              <span>Make a new list, named {NEW_NAME}</span>
            </label>
          )}
        </fieldset>
      )}
      {a.error && <ErrorBox error={a.error} />}
      <div class="row">
        {found?.account_id ? (
          <button type="submit" class="btn primary" disabled={a.busy || !chosen}>
            {a.busy && <Spinner label="Connecting" />} Connect
          </button>
        ) : (
          <button type="submit" class="btn primary" disabled={a.busy || !token.trim()}>
            {a.busy && <Spinner label="Asking Cloudflare" />} Next
          </button>
        )}
        <button type="button" class="btn" onClick={onClose}>
          Cancel
        </button>
      </div>
    </form>
  );
}

/** When the page's token ends. */
function Expiry({ at }: { at: number }) {
  const left = at - Date.now();
  if (left <= 0) return <Banner level="bad" title="The token has expired">Make a new one and press Change.</Banner>;
  if (left < 14 * DAY)
    return (
      <Banner level="warn" title={`The token ends in ${Math.ceil(left / DAY)} ${Math.ceil(left / DAY) === 1 ? "day" : "days"}`}>
        Make a new one and press Change before then.
      </Banner>
    );
  return (
    <p class="muted small">
      The token ends <Time ms={at} />.
    </p>
  );
}

/** How the server is connected, and everything that changes that. `onConnected` checks the new list. */
export function ListConnection({ list, onConnected, onChanged }: { list: List; onConnected: () => void; onChanged: () => void }) {
  const [open, setOpen] = useState(false);
  const a = useAction();
  const act = (fn: () => Promise<unknown>, said: string) =>
    a.run(async () => {
      await fn();
      toast(said);
      onChanged();
    });
  const l = list;
  // a server from before the page could connect
  if (l.source === undefined) return null;
  return (
    <div class="stack" data-testid="list-connection">
      {l.source === "secrets" && (
        <>
          <p>This connection is set up with the three Worker secrets. They win over anything set here.</p>
          <details>
            <summary>Move it in here</summary>
            <p class="small">
              Nothing moves by itself. In the Worker's settings at Cloudflare, delete <code>CF_LIST_TOKEN</code>, <code>CF_ACCOUNT_ID</code> and <code>CF_LIST_ID</code>. Then come back at once, press Connect Cloudflare and choose
              the same list. You need a new token. Invite nobody in between.
            </p>
          </details>
        </>
      )}
      {l.locked === "secrets_invalid" && (
        <Banner level="bad" title="The Worker secrets cannot be used">
          CF_ACCOUNT_ID or CF_LIST_ID is not an id. Correct them in the Worker's settings at Cloudflare.
        </Banner>
      )}
      {l.source === "page" && l.locked && (
        <Banner level="bad" title="The stored token cannot be opened">
          The server's SETTINGS_KEY changed or is missing. Press Change and give a new token.
        </Banner>
      )}
      {l.source === "page" && l.configured && (
        <p class="small">The Access application of this site needs an Allow policy that includes the emails in this list. Keep a rule that lets you in without it.</p>
      )}
      {l.token_expires_at ? <Expiry at={l.token_expires_at} /> : null}
      {(l.refused_additions?.length ?? 0) > 0 && (
        <p class="wrapany">Cloudflare refused {l.refused_additions!.join(", ")} for the login list.</p>
      )}
      {l.former?.map((f) => (
        <div class="stack" key={f.list_id} data-testid="former-list">
          <p class="wrapany">
            foxsync added {f.count} {f.count === 1 ? "address" : "addresses"} to {f.name ? `the list ${f.name}` : "a list used before"}, which is not connected now. They stay there: connect that list again, or remove them at
            Cloudflare under Lists. {f.addresses.join(", ")}
            {f.count > f.addresses.length && ` and ${f.count - f.addresses.length} more`}
          </p>
          <div>
            <HoldButton label="Hold to forget" class="sm" title="Hold for 3 seconds: foxsync forgets that it added these" onDone={() => act(() => adm().listForget(f.list_id || "unknown"), "Forgotten.")} />
          </div>
        </div>
      ))}
      {a.error && <ErrorBox error={a.error} />}
      {open && l.settings_key !== "ok" && (
        <SettingsKeySetup title="One thing is missing before the token can be stored" why="The server needs a key to lock the token with. You do this once." onReady={onChanged} />
      )}
      {open && l.settings_key === "ok" && (
        <ConnectForm
          onClose={() => setOpen(false)}
          onDone={() => {
            setOpen(false);
            onConnected();
          }}
        />
      )}
      {!open && l.source !== "secrets" && (
        <div class="row">
          <button type="button" class={"btn" + (l.source === null ? " primary" : "")} onClick={() => setOpen(true)}>
            {l.source === null ? "Connect Cloudflare" : "Change"}
          </button>
          {l.source === "page" && <HoldButton label="Hold to disconnect" title="Hold for 3 seconds. The list at Cloudflare stays as it is." onDone={() => act(() => adm().listDisconnect(), "Disconnected. The list at Cloudflare is as it was.")} />}
        </div>
      )}
    </div>
  );
}
