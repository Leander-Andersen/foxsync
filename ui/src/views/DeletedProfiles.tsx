import { absTime } from "../format";
import { isLocal, local, refresh, remote, toast, useAsync } from "../store";
import type { Overview } from "../types";

// Deleted synced profiles and the way back (DESIGN section 92). The server never removes a deleted profile, so undo has
// no end date. Undoing needs the signed-in person: the local app leads to the profile's page on the website.

export async function undoDelete(id: string, name: string): Promise<void> {
  try {
    await remote().undeleteProfile(id);
    await refresh();
    toast(`"${name}" is back.`);
  } catch (e) {
    toast((e as Error).message, true);
  }
}

export function DeletedProfiles({ ov }: { ov: Overview }) {
  // a computer is not told about deleted profiles in its overview; it has a list of its own
  const mine = useAsync(async () => (isLocal() ? { list: await local().deletedProfiles(), server: (await local().status()).server } : null), [ov.checked_at]);
  const list = isLocal() ? (mine.data?.list ?? []) : ov.profiles.filter((p) => p.deleted_at).map((p) => ({ id: p.id, name: p.name, deleted_at: p.deleted_at! }));
  if (list.length === 0) return null;
  const sorted = [...list].sort((a, b) => b.deleted_at - a.deleted_at);
  return (
    <section class="block" style="margin-bottom:var(--s5)" aria-label="Deleted profiles" data-testid="deleted-profiles">
      <header>
        <h2>Deleted profiles</h2>
        <span class="sub">No longer synced, still kept on the server</span>
      </header>
      <div class="card pad stack">
        {sorted.map((p) => (
          <div class="row" key={p.id} data-testid="deleted-row">
            <div>
              <strong>{p.name}</strong>
              <div class="muted small">Deleted {absTime(p.deleted_at)}</div>
            </div>
            <span class="right">
              {isLocal() ? (
                <a class="btn" href={`${mine.data!.server}/app/#/profile/${p.id}`} target="_blank" rel="noopener">
                  Undo delete on the website
                </a>
              ) : (
                <button class="btn" onClick={() => void undoDelete(p.id, p.name)}>
                  Undo delete
                </button>
              )}
            </span>
          </div>
        ))}
        <p class="muted small">
          There is no date after which this cannot be undone: the server does not remove a deleted profile, and its data keeps counting towards your storage. Older versions are thinned out as for any profile. Undoing does not link computers again.
          {isLocal() && " Only you can undo it, signed in on the website; a computer cannot."}
        </p>
      </div>
    </section>
  );
}
