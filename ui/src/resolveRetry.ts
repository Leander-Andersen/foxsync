/**
 * Resolves the picks of one layer of one profile. The resolve call of another layer (it pushes first) or another
 * computer can move this layer's head, so the snapshot the picks were listed under is then stale: read the layer's
 * conflicts again and apply the same picks once more on the new snapshot, a few times at most. Returns null when nothing
 * is left to resolve (resolved elsewhere meanwhile); throws the stale error when the head kept moving.
 */
export async function resolveWithRetry<C extends { id: string; snapshot: string }, R>(
  list: C[],
  run: (snapshot: string, cs: C[]) => Promise<R>,
  reread: () => Promise<C[]>,
  isStale: (e: unknown) => boolean,
): Promise<R | null> {
  const ids = new Set(list.map((c) => c.id));
  let cs = list;
  for (let attempt = 1; ; attempt++) {
    try {
      return await run(cs[0]!.snapshot, cs);
    } catch (e) {
      if (!isStale(e) || attempt >= 4) throw e;
    }
    cs = (await reread()).filter((c) => ids.has(c.id));
    if (cs.length === 0) return null;
  }
}
