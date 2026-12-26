import { useState } from "preact/hooks";
import { absTime } from "../format";
import { purgeApi } from "../purgeApi";
import { isLocal, refresh, toast, useAsync } from "../store";
import { HoldButton, Spinner } from "../ui";

/**
 * For the row of a deleted profile: when it is removed for good, and "Delete now" (DESIGN section 93). Website only: a
 * computer's login cannot delete.
 */
export function RemoveForGood({ id, name, removeAt, onDone }: { id: string; name: string; removeAt?: number; onDone?: () => void }) {
  if (isLocal()) return null;
  return <Remove id={id} name={name} removeAt={removeAt} onDone={onDone} />;
}

function Remove({ id, name, removeAt, onDone }: { id: string; name: string; removeAt?: number; onDone?: () => void }) {
  const q = useAsync(async () => (removeAt === undefined ? purgeApi.deletedProfiles() : null), [id]);
  const [busy, setBusy] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const at = removeAt ?? q.data?.find((p) => p.id === id)?.remove_at;
  const remove = async () => {
    setBusy(true);
    try {
      while (!(await purgeApi.deleteNow(id)).done);
      toast(`"${name}" was removed for good. Its files disappear from the server within two days.`);
      await refresh();
      onDone?.();
    } catch (e) {
      toast((e as Error).message, true);
      setAttempt((n) => n + 1); // a fresh button
    } finally {
      setBusy(false);
    }
  };
  return (
    // the date above the button and wider than it with its hint: a button that moves while held would let go
    <span style="display:inline-flex;flex-direction:column;align-items:flex-start;gap:4px;min-width:20em" data-testid="remove-for-good">
      {at !== undefined && <span class="muted small">Removed for good on {absTime(at)}</span>}
      {busy ? (
        <span role="status">
          <Spinner /> Removing…
        </span>
      ) : (
        <HoldButton key={attempt} label="Delete now" class="sm" title={`Hold for 3 seconds to delete "${name}" for ever. There is no undo.`} onDone={() => void remove()} />
      )}
    </span>
  );
}
