import { localDate } from "../time";
import { useState } from "preact/hooks";
import { familyName } from "../format";
import { local, refresh, toast, useOverview } from "../store";
import type { DeletedNotice } from "../types";
import { Banner, ConfirmDialog } from "../ui";
import { HoldDialog } from "./HoldDialog";

/**
 * "Deleted on the server" notices (DESIGN section 24), local app only. This computer unlinked the local profile by itself
 * when its synced profile was deleted, and kept it; the owner decides here: keep it as a normal profile, or move it to the trash. When the synced profile was restored meanwhile, the way back is
 * "Sync again".
 */
export function DeletedNotices() {
  const { data: ov } = useOverview();
  const [busy, setBusy] = useState("");
  const [trash, setTrash] = useState<DeletedNotice | null>(null);
  const [again, setAgain] = useState<DeletedNotice | null>(null);
  const list = ov?.notices ?? [];
  if (!list.length) return null;
  const keep = async (n: DeletedNotice) => {
    setBusy(n.id);
    try {
      await local().dismissNotice(n.id);
      toast(`"${n.local_name || n.logical_name}" stays on this computer as a normal profile.`);
      await refresh();
    } catch (e) {
      toast((e as Error).message, true);
    } finally {
      setBusy("");
    }
  };
  return (
    <div class="stack" style="margin-bottom:var(--s4)" data-testid="deleted-notices">
      {list.map((n) => {
        const back = !!ov?.profiles.some((p) => p.id === n.logical_id && !p.deleted_at);
        return (
        <Banner key={n.id} level="warn" title={back ? `"${n.logical_name}" was deleted and restored` : `"${n.logical_name}" was deleted from the server${n.deleted_at ? " on " + localDate(n.deleted_at) : ""}`}>
          <div data-testid="deleted-notice">
            The {familyName(n.family)} profile{n.local_name ? ` "${n.local_name}"` : ""} on this computer is no longer synced and was kept.
            {back ? " foxsync syncs it again by itself within a few minutes; Sync again does it now." : " If it is restored, it syncs here again by itself, unless you choose one of these."}
            <div style="margin-top:8px" class="row">
              {back && (
                <button class="btn primary" disabled={!!busy} onClick={() => setAgain(n)} data-testid="notice-relink">
                  Sync again
                </button>
              )}{" "}
              <button class="btn" disabled={!!busy} onClick={() => keep(n)} data-testid="notice-keep">
                Keep as a normal profile
              </button>{" "}
              <button class="btn danger" disabled={!!busy} onClick={() => setTrash(n)} data-testid="notice-trash">
                Move to trash
              </button>
            </div>
          </div>
        </Banner>
        );
      })}
      {again && (
        <ConfirmDialog
          title={`Sync "${again.local_name || again.logical_name}" to "${again.logical_name}" again?`}
          confirmLabel="Sync again"
          onClose={() => setAgain(null)}
          onConfirm={async () => {
            // the ordinary link, keeping both sides: what changed here since the delete is not overwritten
            const r = await local().job<{ transfer_pending?: boolean }>("link", { path: again.path, to: again.logical_id, intent: "merge" });
            // linking closes the notice by itself; this is for an app that started before that
            await local().dismissNotice(again.id).catch(() => {});
            toast(r?.transfer_pending ? `Added. foxsync brings together the two by itself as soon as ${familyName(again.family)} is closed.` : `"${again.logical_name}" syncs again.`);
            await refresh();
          }}
        >
          <p>
            Both sides are kept: what changed here since then is merged with the synced profile, and where both changed the same thing you choose under <a href="#/conflicts">Conflicts</a>. A backup of the files is taken first; if the browser is open, this happens when you close it.
          </p>
        </ConfirmDialog>
      )}
      {trash && (
        <HoldDialog
          title={`Move "${trash.local_name || trash.logical_name}" to the trash?`}
          label="Move to trash"
          onClose={() => setTrash(null)}
          onConfirm={async () => {
            const r = await local().trashNotice(trash.id);
            toast(r.trash ? `"${r.name}" was moved to ${r.trash}.` : `"${r.name}" was already gone.`);
            await refresh();
          }}
        >
          <p>
            The folder moves to foxsync's trash and leaves the browser's profile list. Nothing is erased: you can restore it from <a href="#/local">This computer</a>. The browser must be closed.
          </p>
          <p class="small">
            Folder: <code>{trash.path}</code>
          </p>
        </HoldDialog>
      )}
    </div>
  );
}
