/**
 * Resolves the picks of one layer of one profile. The resolve call of another layer (it pushes first) can move this
 * layer's head, so the snapshot the picks were listed under is then stale: read the layer's conflicts again and apply the
 * same picks once more on the new snapshot. Returns null when nothing is left to resolve (resolved elsewhere meanwhile).
 */
export async function resolveWithRetry<C extends { id: string; snapshot: string }, R>(
  list: C[],
  run: (snapshot: string, cs: C[]) => Promise<R>,
  reread: () => Promise<C[]>,
  isStale: (e: unknown) => boolean,
): Promise<R | null> {
  try {
    return await run(list[0]!.snapshot, list);
  } catch (e) {
    if (!isStale(e)) throw e;
  }
  const ids = new Set(list.map((c) => c.id));
  const again = (await reread()).filter((c) => ids.has(c.id));
  if (again.length === 0) return null;
  return run(again[0]!.snapshot, again);
}
