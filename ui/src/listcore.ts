/** The part of list.tsx without a screen: when to ask the server, which answer counts, and what stays shown. */

/** One page of a list as the pages use it (the server answers with `next_cursor` and `total`, 0.13 design 1.2). */
export interface PageResult<R> {
  rows: R[];
  next_cursor: string | null;
  total: number;
}
export type FetchPage<P, R> = (params: P, cursor: string | null) => Promise<PageResult<R>>;

export interface ListState<R> {
  /** null until the first answer; kept while a newer one is on its way */
  rows: R[] | null;
  total: number;
  next: string | null;
  loading: boolean;
  error: Error | null;
}

export const emptyList = <R>(): ListState<R> => ({ rows: null, total: 0, next: null, loading: true, error: null });

export const TYPING_MS = 250;

export function createList<P, R>(fetchPage: FetchPage<P, R>, onChange: (s: ListState<R>) => void, delay = TYPING_MS) {
  let state = emptyList<R>();
  let params: { value: P } | null = null;
  let seq = 0; // only the answer to the newest request counts
  let timer: ReturnType<typeof setTimeout> | undefined;

  const emit = (patch: Partial<ListState<R>>) => {
    state = { ...state, ...patch };
    onChange(state);
  };

  const ask = (cursor: string | null) => {
    const my = ++seq;
    emit({ loading: true, error: null });
    fetchPage(params!.value, cursor).then(
      (page) => {
        if (my !== seq) return;
        const rows = cursor === null ? page.rows : [...(state.rows ?? []), ...page.rows];
        emit({ rows, total: page.total, next: page.next_cursor, loading: false });
      },
      (error: Error) => {
        if (my === seq) emit({ loading: false, error });
      },
    );
  };

  return {
    /** New search text or filters. The first call asks at once, later ones wait until the typing pauses. */
    set(value: P): void {
      const first = params === null;
      params = { value };
      clearTimeout(timer);
      if (first) return ask(null);
      seq++; // an answer still on its way belongs to the old text
      emit({ loading: true, error: null, next: null }); // and so does "more"
      timer = setTimeout(() => ask(null), delay);
    },
    /** The next page, added below. */
    more(): void {
      if (state.loading || state.next === null) return;
      ask(state.next);
    },
    /** The first page again (after a change, or "try again"). */
    reload(): void {
      if (params === null) return;
      clearTimeout(timer);
      ask(null);
    },
    dispose(): void {
      clearTimeout(timer);
      seq++;
    },
  };
}

/** What the account picker lists: at most `max`, without the excluded ids. */
export function pickRows<T extends { id: string }>(rows: T[], exclude: string[], max: number): T[] {
  return rows.filter((r) => !exclude.includes(r.id)).slice(0, max);
}
