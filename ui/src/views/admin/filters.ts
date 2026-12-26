import { useEffect, useState } from "preact/hooks";
import { parseHash, setQuery, useRoute } from "../../store";

/**
 * Search text and filters that live in the address (`?q=...`): back and reload keep them. Returns the values ("" when
 * absent) and a setter. The state is kept here too, so typing never waits for the address to follow.
 */
export function useFilters<K extends string>(keys: readonly K[]): [Record<K, string>, (v: Partial<Record<K, string>>) => void] {
  const route = useRoute();
  // the address as it is now, not as it was when this render began: a character typed since must not be undone
  const read = () => {
    const { query } = parseHash();
    return Object.fromEntries(keys.map((k) => [k, query.get(k) ?? ""])) as Record<K, string>;
  };
  const [values, setValues] = useState(read);
  const address = route.query.toString();
  useEffect(() => {
    setValues(read());
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [address]);
  const set = (v: Partial<Record<K, string>>) => {
    setValues((old) => ({ ...old, ...v }));
    setQuery(v as Record<string, string>);
  };
  return [values, set];
}

/** A row that moved to a later page while reading (sorted by last seen or storage) is shown once. */
export function once<R>(rows: R[], id: (r: R) => string): R[] {
  const seen = new Set<string>();
  return rows.filter((r) => !seen.has(id(r)) && !!seen.add(id(r)));
}
