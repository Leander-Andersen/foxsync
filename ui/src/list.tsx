import { useEffect, useRef, useState } from "preact/hooks";
import type { AdminAccountRow } from "./adminapi/accounts";
import { createList, emptyList, pickRows, type FetchPage, type ListState } from "./listcore.ts";
import { remote } from "./store";
import { ErrorBox, Spinner } from "./ui";

export type { FetchPage, PageResult } from "./listcore.ts";

/** A searched, paged list. `params` (search text, filters) is compared by value. */
export function useList<P, R>(fetchPage: FetchPage<P, R>, params: P): ListState<R> & { more: () => void; reload: () => void } {
  const [state, setState] = useState<ListState<R>>(emptyList);
  const latest = useRef(fetchPage);
  latest.current = fetchPage;
  const list = useRef<ReturnType<typeof createList<P, R>> | null>(null);
  const key = JSON.stringify(params);
  useEffect(() => {
    const l = createList<P, R>((p, c) => latest.current(p, c), setState);
    list.current = l;
    return () => {
      l.dispose();
      list.current = null;
    };
  }, []);
  useEffect(() => {
    list.current?.set(params);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key]);
  return { ...state, more: () => list.current?.more(), reload: () => list.current?.reload() };
}

let searchIds = 0;

export function SearchBox({ label, placeholder, value, onInput }: { label: string; placeholder?: string; value: string; onInput: (v: string) => void }) {
  const [id] = useState(() => "search-" + ++searchIds);
  const input = useRef<HTMLInputElement>(null);
  return (
    <div class="searchbox">
      <label for={id}>{label}</label>
      <div class="row">
        <input id={id} ref={input} class="input" type="search" maxLength={100} autocomplete="off" spellcheck={false} placeholder={placeholder} value={value} onInput={(e) => onInput((e.target as HTMLInputElement).value)} />
        {value !== "" && (
          <button
            type="button"
            class="btn"
            aria-label="Clear search"
            onClick={() => {
              onInput("");
              input.current?.focus();
            }}
          >
            Clear
          </button>
        )}
      </div>
    </div>
  );
}

/** "50 of 312" and the button for the next page. `onMore` is left out when there is none. */
export function ListFoot({ shown, total, onMore, busy, size = 50, over }: { shown: number; total: number; onMore?: () => void; busy?: boolean; size?: number; /** the server stopped counting at `total` */ over?: boolean }) {
  return (
    <div class="row listfoot">
      <span class="muted small" aria-live="polite">
        {shown} of {over ? "more than " : ""}
        {total}
      </span>
      {onMore && (shown < total || over) && (
        <button type="button" class="btn" onClick={onMore} disabled={busy}>
          {busy && <Spinner />} Show {over ? size : Math.min(size, total - shown)} more
        </button>
      )}
    </div>
  );
}

const PICK_MAX = 10;

/** Choose one account by searching for it, instead of a select that holds every account. */
export function AccountPicker({ onPick, exclude = [], fetchPage }: { onPick: (a: AdminAccountRow) => void; exclude?: string[]; fetchPage?: FetchPage<{ q: string }, AdminAccountRow> }) {
  const [q, setQ] = useState("");
  const list = useList<{ q: string }, AdminAccountRow>(fetchPage ?? ((p, cursor) => remote().admin.accountsPage({ q: p.q.trim(), limit: PICK_MAX + exclude.length, cursor })), { q });
  const rows = pickRows(list.rows ?? [], exclude, PICK_MAX);
  return (
    <div class="picker">
      <SearchBox label="Find an account" placeholder="Name or email address" value={q} onInput={setQ} />
      {list.error && <ErrorBox error={list.error} retry={list.reload} />}
      {list.loading && <Spinner label="Searching" />}
      {!list.loading && !list.error && rows.length === 0 && <p class="muted small">No account matches.</p>}
      <ul class="picker-results">
        {rows.map((a) => (
          <li key={a.id}>
            <button type="button" class="btn" onClick={() => onPick(a)}>
              <strong>{a.name}</strong> {/* an account named by its address shows it once */}
              <span class="muted small wrapany">{a.identities.filter((e) => e !== a.name).join(", ") || (a.identities.length ? "" : "no email addresses")}</span>
            </button>
          </li>
        ))}
      </ul>
      {list.total - exclude.length > rows.length && rows.length > 0 && <p class="muted small">More accounts match: type more of the name.</p>}
    </div>
  );
}
