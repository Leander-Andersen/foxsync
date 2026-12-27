import { plural } from "../format";
import { purgeApi } from "../purgeApi";
import { IconChevron, Time } from "../ui";
import { isLocal, local, refresh, remote, toast, useAsync } from "../store";
import type { Overview } from "../types";
import { RemoveForGood } from "./RemoveDeleted";

// Deleted synced profiles and the way back (DESIGN sections 92 and 93). A deleted profile can be brought back until the
// day the server removes it for good. Undoing needs the signed-in person: the local app leads to the profile's page on
// the website.

export async function undoDelete(id: string, name: string): Promise<void> {
  try {
    await remote().undeleteProfile(id);
    await refresh();
    toast(`"${name}" is back. Your computers sync it again within a few minutes.`);
  } catch (e) {
    toast((e as Error).message, true);
  }
}

/** Behind a closed line; open when there is nothing else on the page (`alone`). */
export function DeletedProfiles({ ov, alone = false }: { ov: Overview; alone?: boolean }) {
  // a computer is not told about deleted profiles in its overview; it has a list of its own
  const mine = useAsync(async () => (isLocal() ? { list: await local().deletedProfiles(), server: (await local().status()).server } : null), [ov.checked_at]);
  const web = ov.profiles.filter((p) => p.deleted_at);
  // the website's overview has no removal dates: they come from their own list
  const dates = useAsync(async () => (isLocal() || web.length === 0 ? null : purgeApi.deletedProfiles()), [ov.checked_at, web.map((p) => p.id).join()]);
  const list: { id: string; name: string; deleted_at: number; remove_at?: number }[] = isLocal()
    ? (mine.data?.list ?? [])
    : web.map((p) => ({ id: p.id, name: p.name, deleted_at: p.deleted_at!, remove_at: dates.data?.find((x) => x.id === p.id)?.remove_at }));
  if (list.length === 0) return null;
  const sorted = [...list].sort((a, b) => b.deleted_at - a.deleted_at);
  return (
    <section class="block" style="margin-bottom:var(--s5)" aria-label="Deleted profiles" data-testid="deleted-profiles">
      <details class="deleted" open={alone}>
        <summary data-testid="deleted-summary">
          <span class="arrow">
            <IconChevron />
          </span>
          {plural(list.length, "deleted profile")}
        </summary>
        <div class="card pad stack">
        <p class="muted small">No longer synced, kept until the day shown.</p>
        {sorted.map((p) => (
          <div class="row" key={p.id} data-testid="deleted-row">
            <div>
              <strong>{p.name}</strong>
              <div class="muted small">Deleted <Time ms={p.deleted_at} exact /></div>
              {isLocal() && !!p.remove_at && <div class="muted small">Removed for good <Time ms={p.remove_at} exact /></div>}
            </div>
            <span class="right row" style="flex-wrap:wrap;align-items:flex-end">
              {isLocal() ? (
                <a class="btn" href={`${mine.data!.server}/app/#/profile/${p.id}`} target="_blank" rel="noopener">
                  Undo delete on the website
                </a>
              ) : (
                <>
                  <button class="btn" onClick={() => void undoDelete(p.id, p.name)}>
                    Undo delete
                  </button>
                  {p.remove_at !== undefined && <RemoveForGood id={p.id} name={p.name} removeAt={p.remove_at} />}
                </>
              )}
            </span>
          </div>
        ))}
        <p class="muted small">
          A deleted profile is kept for 30 days and counts towards your storage until then. After the day shown it is removed for good and cannot be brought back. Delete now removes it at once; its files disappear from the server within two days. Undoing does not link computers again.
          {isLocal() && " Only you can undo it or remove it, signed in on the website; a computer cannot."}
        </p>
        </div>
      </details>
    </section>
  );
}
