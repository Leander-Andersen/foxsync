// The server refuses a change that deletes more until it is told "yes" to exactly what it named (409 would_delete:
// accounts, reason, versions, confirm). Used by the backup pages and by the storage limit and merge of an account.
import type { Confirm } from "../../adminapi/backup";
import { ApiError } from "../../backend";
import { HoldButton } from "../../ui";
import { deletionWords } from "./backup/words";

export type Refused = { extra: Record<string, unknown>; n: number };

/** The refusal in `e`, or null when `e` is something else. `n` makes a new hold button each time. */
export function refusalOf(e: unknown, before: Refused | null): Refused | null {
  return e instanceof ApiError && e.code === "would_delete" ? { extra: e.extra ?? {}, n: (before?.n ?? 0) + 1 } : null;
}

export function Refusal({ refused, label, onConfirm, onBack, back = "Keep things as they are" }: {
  refused: Refused;
  label: string;
  onConfirm: (confirm: Confirm) => void;
  onBack: () => void;
  back?: string;
}) {
  return (
    <div class="review" data-testid="refusal">
      <p class="impact bad" role="alert">
        {deletionWords(refused.extra)}
      </p>
      <div class="row">
        <HoldButton key={refused.n} label={label} busyLabel="Saving…" onDone={() => onConfirm({ accept_deletions: true, confirm: refused.extra.confirm })} />
        <button type="button" class="btn" onClick={onBack}>
          {back}
        </button>
      </div>
    </div>
  );
}
