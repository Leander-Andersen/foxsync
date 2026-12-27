import { useState } from "preact/hooks";
import { plural } from "../../format";
import { AccountPicker } from "../../list";
import { remote, toast } from "../../store";
import type { AdminAccount, AdminAccountRow } from "../../adminapi/accounts";
import type { Confirm } from "../../adminapi/backup";
import { Refusal, refusalOf, type Refused } from "./refusal";
import { Banner, Dialog, ErrorBox, HoldButton, Spinner, useAction } from "../../ui";

const adm = () => remote().admin;

export function MergeDialog({ target, onClose, onDone }: { target: AdminAccount; onClose: () => void; onDone: () => void }) {
  const [src, setSrc] = useState<AdminAccountRow | null>(null);
  const [typed, setTyped] = useState("");
  const a = useAction();
  const [keepGroup, setKeepGroup] = useState(true);
  const [refused, setRefused] = useState<Refused | null>(null);
  const ok = !!src && typed.trim() === src.name;
  const [tries, setTries] = useState(0);
  const run = async (confirm: Confirm = { accept_deletions: false }) => {
    if (!src) return;
    const done = await a.run(async () => {
      try {
        await adm().merge(target.id, src.id, keepGroup && !!src.backup_group, confirm);
      } catch (e) {
        const r = refusalOf(e, refused);
        if (!r) throw e;
        setRefused(r);
        return false;
      }
      return true;
    });
    if (done) {
      toast(`"${src.name}" was merged into "${target.name}".`);
      onDone();
      onClose();
    }
  };
  return (
    <Dialog
      title={`Merge into "${target.name}"`}
      label="Merge accounts"
      onClose={() => !a.busy && onClose()}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            Cancel
          </button>
          {ok && !a.busy && !refused ? (
            <HoldButton key={tries} label="Hold to merge" busyLabel="Merging…" onDone={() => (setTries((n) => n + 1), void run())} />
          ) : (
            <button type="button" class="btn hold" disabled>
              {a.busy && <Spinner />} {a.busy ? "Merging…" : "Hold to merge"}
            </button>
          )}
        </>
      }
    >
      <div class="stack">
        {src ? (
          <p class="picked">
            <span>
              Account to merge from (it is removed): <strong>{src.name}</strong>
            </span>
            <button type="button" class="btn sm" onClick={() => (setSrc(null), setTyped(""), setRefused(null))}>
              Choose another
            </button>
          </p>
        ) : (
          <>
            <p class="small">Choose the account to merge from. It is removed afterwards.</p>
            <AccountPicker exclude={[target.id]} onPick={(x) => (setSrc(x), setTyped(""), setRefused(null))} />
          </>
        )}
        {src && (
          <>
            <Banner level="warn" title={`"${src.name}" will be merged INTO "${target.name}"`}>
              All {plural(src.identities.length, "email")}, {plural(src.device_count, "device")} and {plural(src.profile_count, "profile")} of <strong>{src.name}</strong> move to <strong>{target.name}</strong>, together with its encryption keys. <strong>{src.name}</strong> is then deleted. This cannot be undone.
            </Banner>
            <ul class="small">
              <li>
                The two accounts use different encryption keys. Afterwards the computers of <strong>{target.name}</strong> lack the keys of <strong>{src.name}</strong>, and the other way round, so every computer will need keys shared before it can read all profiles. Do that from Computers, Share key, on a computer that has them.
              </li>
              <li>Until then a computer skips profiles it cannot decrypt. Nothing is lost.</li>
              <li>A profile whose name already exists in {target.name} gets the suffix " (merged)". {target.name}'s primary key stays primary.</li>
            </ul>
            <label class="field">
              Type <code>{src.name}</code> to confirm
              <input class="input" value={typed} autocomplete="off" spellcheck={false} onInput={(e) => setTyped((e.target as HTMLInputElement).value)} />
            </label>
          </>
        )}
        {src?.backup_group && (
          <label class="bk-check">
            <input type="checkbox" checked={keepGroup} onChange={(e) => (setKeepGroup((e.target as HTMLInputElement).checked), setRefused(null))} />
            <span>The moved profiles stay in the backup group “{src.backup_group.name}”</span>
          </label>
        )}
        {refused && ok && <Refusal refused={refused} label="Hold to merge anyway" back="Do not merge" onConfirm={(c) => void run(c)} onBack={onClose} />}
        {a.error && <ErrorBox error={a.error} what="The merge did not happen" />}
      </div>
    </Dialog>
  );
}
