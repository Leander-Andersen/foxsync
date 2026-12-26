import { useState } from "preact/hooks";
import { plural } from "../../format";
import { remote, toast, useAsync } from "../../store";
import type { AdminAccount } from "../../adminapi/accounts";
import { Banner, Dialog, ErrorBox, Loading, Spinner, useAction } from "../../ui";

const adm = () => remote().admin;

export function MergeDialog({ target, onClose, onDone }: { target: AdminAccount; onClose: () => void; onDone: () => void }) {
  const list = useAsync(() => adm().accounts(), []);
  const [sid, setSid] = useState("");
  const [typed, setTyped] = useState("");
  const a = useAction();
  const others = (list.data ?? []).filter((x) => x.id !== target.id);
  const src = others.find((x) => x.id === sid) ?? null;
  const ok = !!src && typed.trim() === src.name;
  const run = async () => {
    if (!src) return;
    const done = await a.run(async () => {
      await adm().merge(target.id, src.id);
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
          <button class="btn danger solid" disabled={!ok || a.busy} onClick={run}>
            {a.busy && <Spinner />} Merge accounts
          </button>
        </>
      }
    >
      <div class="stack">
        <label class="field">
          Account to merge from (it is removed)
          <select class="input" value={sid} onChange={(e) => (setSid((e.target as HTMLSelectElement).value), setTyped(""))}>
            <option value="">Choose an account…</option>
            {others.map((x) => (
              <option key={x.id} value={x.id}>
                {x.name} ({x.identities.join(", ") || "no emails"})
              </option>
            ))}
          </select>
        </label>
        {list.loading && <Loading what="Loading accounts…" />}
        {list.error && <ErrorBox error={list.error} retry={list.reload} />}
        {src && (
          <>
            <Banner level="warn" title={`"${src.name}" will be merged INTO "${target.name}"`}>
              All {plural(src.identities.length, "email")}, {plural(src.device_count, "device")} and {plural(src.profile_count, "profile")} of <strong>{src.name}</strong> move to <strong>{target.name}</strong>, together with its encryption keys. <strong>{src.name}</strong> is then deleted. This cannot be undone.
            </Banner>
            <ul class="small">
              <li>
                The two accounts use different encryption keys. Afterwards the devices of <strong>{target.name}</strong> lack the keys of <strong>{src.name}</strong>, and the other way round, so every device will need keys shared before it can read all profiles. Do that from Devices, Share key, on a computer that has them.
              </li>
              <li>Until then a device skips profiles it cannot decrypt. Nothing is lost.</li>
              <li>A profile whose name already exists in {target.name} gets the suffix " (merged)". {target.name}'s primary key stays primary.</li>
            </ul>
            <label class="field">
              Type <code>{src.name}</code> to confirm
              <input class="input" value={typed} autocomplete="off" spellcheck={false} onInput={(e) => setTyped((e.target as HTMLInputElement).value)} />
            </label>
          </>
        )}
        {a.error && <ErrorBox error={a.error} what="The merge did not happen" />}
      </div>
    </Dialog>
  );
}
