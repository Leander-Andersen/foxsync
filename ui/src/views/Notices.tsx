import { useEffect, useState } from "preact/hooks";
import { absTime, familyName } from "../format";
import { local, refresh, toast, useAsync, useOverview } from "../store";
import type { DeletedNotice } from "../types";
import { Banner, ConfirmDialog } from "../ui";

/**
 * "Deleted on the server" notices (DESIGN section 24), local app only. This computer unlinked the local profile by itself
 * when its synced profile was deleted, and kept it; the owner decides here: keep it as a normal profile, or move it to the trash.
 */
export function DeletedNotices() {
  const ov = useOverview();
  const q = useAsync(() => local().notices(), [ov.updatedAt]);
  const [busy, setBusy] = useState("");
  const [trash, setTrash] = useState<DeletedNotice | null>(null);
  useEffect(() => {
    const t = setInterval(() => document.visibilityState === "visible" && q.reload(), 20000);
    return () => clearInterval(t);
  }, []);
  const list = q.data ?? [];
  if (!list.length) return null;
  const keep = async (n: DeletedNotice) => {
    setBusy(n.id);
    try {
      await local().dismissNotice(n.id);
      toast(`"${n.local_name || n.logical_name}" stays on this computer as a normal profile.`);
      q.reload();
      await refresh();
    } catch (e) {
      toast((e as Error).message, true);
    } finally {
      setBusy("");
    }
  };
  return (
    <div class="stack" style="margin-bottom:var(--s4)" data-testid="deleted-notices">
      {list.map((n) => (
        <Banner key={n.id} level="warn" title={`"${n.logical_name}" was deleted from the server${n.deleted_at ? " on " + absTime(n.deleted_at).slice(0, 10) : ""}`}>
          <div data-testid="deleted-notice">
            The {familyName(n.family)} profile{n.local_name ? ` "${n.local_name}"` : ""} on this computer was unlinked and kept.
            <div style="margin-top:8px" class="row">
              <button class="btn" disabled={!!busy} onClick={() => keep(n)} data-testid="notice-keep">
                Keep as a normal profile
              </button>{" "}
              <button class="btn danger" disabled={!!busy} onClick={() => setTrash(n)} data-testid="notice-trash">
                Move to trash
              </button>
            </div>
          </div>
        </Banner>
      ))}
      {trash && (
        <ConfirmDialog
          title={`Move "${trash.local_name || trash.logical_name}" to the trash?`}
          confirmLabel="Move to trash"
          danger
          onClose={() => setTrash(null)}
          onConfirm={async () => {
            const r = await local().trashNotice(trash.id);
            toast(r.trash ? `"${r.name}" was moved to ${r.trash}.` : `"${r.name}" was already gone.`);
            q.reload();
            await refresh();
          }}
        >
          <p>
            The folder moves to foxsync's trash and leaves the browser's profile list. Nothing is erased: you can restore it from <a href="#/local">This computer</a>. The browser must be closed.
          </p>
          <p class="small">
            Folder: <code>{trash.path}</code>
          </p>
        </ConfirmDialog>
      )}
    </div>
  );
}
