/**
 * Resolves the picks of one layer of one profile. The resolve call of another layer (it pushes first) or another
 * computer can move this layer's head, so the snapshot the picks were listed under is then stale: read the layer's
 * conflicts again and apply the same picks once more on the new snapshot, a few times at most. A pick whose value in use
 * is not the one the owner saw is left out and returned in `changed`. `result` is null when nothing was left to resolve;
 * throws the stale error when the head kept moving.
 */
export async function resolveWithRetry<C extends { id: string; snapshot: string; current_hash?: string }, R>(
  list: C[],
  run: (snapshot: string, cs: C[]) => Promise<R>,
  reread: () => Promise<C[]>,
  isStale: (e: unknown) => boolean,
): Promise<{ result: R | null; changed: C[] }> {
  const shown = new Map(list.map((c) => [c.id, c.current_hash]));
  const changed = new Map<string, C>();
  let cs = list;
  for (let attempt = 1; ; attempt++) {
    try {
      return { result: await run(cs[0]!.snapshot, cs), changed: [...changed.values()] };
    } catch (e) {
      if (!isStale(e) || attempt >= 4) throw e;
    }
    cs = [];
    for (const c of await reread()) {
      if (!shown.has(c.id)) continue;
      if (c.current_hash === shown.get(c.id)) cs.push(c);
      else changed.set(c.id, c);
    }
    if (cs.length === 0) return { result: null, changed: [...changed.values()] };
  }
}
