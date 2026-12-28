// What the computers list and the page of one computer share: how a computer is described, and the three dialogs.
import { computerState } from "../../health";
import { ComputerPill } from "../health";
import { useEffect, useState } from "preact/hooks";
import type { AdminDevice, AdminDeviceDetail, SameDevice } from "../../adminapi/devices";
import { plural } from "../../format";
import { remote, toast, useAsync } from "../../store";
import { Banner, Dialog, ErrorBox, HoldButton, Loading, Pill, useAction } from "../../ui";
import { SetUpBlocking } from "./SettingsKey";
import { SECOND_HAND } from "./DeviceRefused";

/** foxsync sends a hardware id from 0.13 on. */
const sendsHardware = (version: string | null) => {
  const m = /^(\d+)\.(\d+)\./.exec(version ?? "");
  return !!m && (Number(m[1]) > 0 || Number(m[2]) >= 13);
};

export function hardwareText(d: AdminDevice): string {
  if (d.hardware === "known") return "Known";
  if (d.hardware === "virtual") return "Virtual machine";
  return sendsHardware(d.agent_version) ? "Not sent" : "Needs 0.13";
}

export function StatePill({ d }: { d: AdminDevice }) {
  return (
    <>
      {d.blocked ? <Pill level="bad">Blocked</Pill> : d.revoked_at ? <Pill level="neutral">Removed</Pill> : <Pill level={["ok", "server"].includes(computerState(d).kind) ? "ok" : "neutral"}>Connected</Pill>}
      {!d.blocked && !d.revoked_at && computerState(d).kind !== "server" && (
        <>
          {" "}
          <ComputerPill d={d} now={Date.now()} />
        </>
      )}
      {!d.blocked && d.matches_block && (
        <>
          {" "}
          <Pill level="warn" title="It has the same hardware as a blocked computer. It is not removed by itself: you decide.">
            Looks like a blocked one
          </Pill>
        </>
      )}
    </>
  );
}

const person = (d: AdminDevice) => d.account.name || d.account.emails[0] || "no account";

/** "2 network cards, 1 disk" */
export function partsText(p: AdminDeviceDetail["parts"]): string {
  return [p.nic && plural(p.nic, "network card"), p.disk && plural(p.disk, "disk"), p.board && plural(p.board, "mainboard")].filter(Boolean).join(", ") || "nothing";
}

/** Why the computer cannot be blocked; "" when it can. */
export function whyNotBlockable(d: AdminDeviceDetail): string {
  switch (d.blockable) {
    case "ok":
      return "";
    case "no_settings_key":
      return "Blocking is not set up on this server yet, so no computer can be blocked.";
    case "invalid_settings_key":
      return "The server's SETTINGS_KEY is not usable, so no computer can be blocked.";
    case "too_few_parts":
      return `There is too little to recognise this computer again (${partsText(d.parts)}; a block needs two parts, not only disks).`;
    case "no_hardware_id":
      if (d.hardware === "virtual") return "This is a virtual machine or a container: it has no hardware of its own.";
      if (!sendsHardware(d.agent_version)) return `This computer runs ${d.agent_version ?? "an old foxsync"} and has not sent a hardware id.`;
      return "This computer has not sent a hardware id yet. It does so within a day of running.";
  }
}

const needsKey = (d: AdminDeviceDetail) => d.blockable === "no_settings_key" || d.blockable === "invalid_settings_key";
export { needsKey };

function OnlyKey({ checked, onChange }: { checked: boolean; onChange: (on: boolean) => void }) {
  return (
    <div data-testid="only-key">
      <Banner level="bad" title="This may be the only computer with the key of this account.">
        Without the recovery key, nobody can open the synced profiles after you remove it. Ask the person to save the recovery key first (foxsync on that computer, Account).
        <label class="pick-row warn-row">
          <input type="checkbox" checked={checked} onChange={(e) => onChange((e.target as HTMLInputElement).checked)} />
          <span>The person has the recovery key, or does not need the synced copy.</span>
        </label>
      </Banner>
    </div>
  );
}

export function RevokeDialog({ d, onClose, onDone }: { d: AdminDevice; onClose: () => void; onDone: () => void }) {
  const a = useAction();
  const [round, setRound] = useState(0);
  const [sure, setSure] = useState(false);
  const det = useAsync(() => remote().admin.device(d.id), [d.id]);
  // unknown counts as "maybe the only one"
  const only = det.data ? !!det.data.only_key : !!det.error;
  const [keySaved, setKeySaved] = useState(false);
  const held = (!det.data && !det.error) || (d.own_account && !sure) || (only && !keySaved);
  return (
    <Dialog
      title={`Remove "${d.name}"?`}
      onClose={() => !a.busy && onClose()}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            Cancel
          </button>
          {held ? (
            <button class="btn" disabled>
              Hold to remove
            </button>
          ) : (
          <HoldButton
            key={round}
            label="Hold to remove"
            busyLabel="Removing…"
            onDone={async () => {
              const ok = await a.run(async () => {
                await remote().admin.revokeDevice(d.id);
                return true;
              });
              if (!ok) return setRound((n) => n + 1);
              toast(`${d.name} was removed.`);
              onDone();
              onClose();
            }}
          />
          )}
        </>
      }
    >
      <p class="wrapany">
        {d.name} stops syncing at once. The bookmarks and passwords already on it stay there. Lost or stolen? Change the passwords saved in its browser, and block it too.
      </p>
      <p class="muted small wrapany">It is a computer of {person(d)}. It can ask to connect again, and someone has to approve that.</p>
      {d.own_account && (
        <label class="pick-row warn-row">
          <input type="checkbox" checked={sure} onChange={(e) => setSure((e.target as HTMLInputElement).checked)} />
          <span>
            <strong>This is a computer of your own account.</strong> It may be the one you are using now.
          </span>
        </label>
      )}
      {only && <OnlyKey checked={keySaved} onChange={setKeySaved} />}
      {a.error && <ErrorBox error={a.error} what="Could not remove" />}
    </Dialog>
  );
}

function SameRow({ s, of, checked, onChange }: { s: SameDevice; of: number; checked: boolean; onChange: (on: boolean) => void }) {
  // an empty box must not read as "not affected"
  const later = !s.match
    ? "Possibly the same computer, or a part that moved. A block of this one does not refuse it."
    : checked
      ? ""
      : s.revoked_at
        ? "Will be refused too at its next connection. Tick to block it now."
        : "Stays connected now, but will be refused too at its next connection. Tick to remove and block it now.";
  return (
    <label class="pick-row">
      <input type="checkbox" checked={checked || s.blocked} disabled={s.blocked} onChange={(e) => onChange((e.target as HTMLInputElement).checked)} />
      <span>
        <strong>{s.name}</strong> <span class="muted">{person(s)}</span>
        <span class="small block-line">
          {s.shared} of {of} {of === 1 ? "part matches" : "parts match"}, {s.blocked ? "already blocked" : s.revoked_at ? "revoked" : "connected"}
        </span>
        {!s.blocked && later && <span class="small block-line">{later}</span>}
        {!s.blocked && s.board_only && <span class="small block-line">{SECOND_HAND}</span>}
      </span>
    </label>
  );
}

/** Fetches the computer itself, so that the list can open it too. */
export function BlockDialog({ id, onClose, onDone }: { id: string; onClose: () => void; onDone: () => void }) {
  const det = useAsync(() => remote().admin.device(id), [id]);
  const d = det.data;
  const a = useAction();
  const [round, setRound] = useState(0);
  const [also, setAlso] = useState<Set<string>>(new Set());
  const [reason, setReason] = useState("");
  const [sure, setSure] = useState(false);
  const [keySaved, setKeySaved] = useState(false);
  useEffect(() => {
    // ticked from the start: the other systems of the same computer in the same account
    if (d) setAlso(new Set(d.same.filter((s) => s.match && !s.blocked && s.account.id === d.account.id).map((s) => s.id)));
  }, [d]);
  const own = !!d && (d.own_account || d.same.some((s) => also.has(s.id) && s.own_account));
  const why = d ? whyNotBlockable(d) : "";
  const block = async () => {
    const r = await a.run(() => remote().admin.blockDevice(id, { reason: reason.trim(), also: [...also], confirm_own: own && sure }));
    if (!r) return setRound((n) => n + 1);
    const only = r.revoked_only.map((x) => x.name).join(", ");
    toast(only ? `${d!.name} is blocked. ${only}: only removed, too little to recognise it again.` : `${d!.name} is blocked.`, !!only);
    onDone();
    onClose();
  };
  const toggle = (s: string) => (on: boolean) =>
    setAlso((old) => {
      const next = new Set(old);
      if (on) next.add(s);
      else next.delete(s);
      return next;
    });
  const groups: [string, SameDevice[]][] = d
    ? [
        ["Same hardware, also in this account", d.same.filter((s) => s.account.id === d.account.id)],
        ["Same hardware, in another account", d.same.filter((s) => s.account.id !== d.account.id)],
      ]
    : [];
  return (
    <Dialog
      title={d ? `Block "${d.name}"` : "Block this computer"}
      onClose={() => !a.busy && onClose()}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            {why ? "Close" : "Cancel"}
          </button>
          {d && !why && ((!own || sure) && (!d.only_key || keySaved) ? <HoldButton key={round} label="Hold to block" busyLabel="Blocking…" onDone={block} /> : <button class="btn" disabled>Hold to block</button>)}
        </>
      }
    >
      {!d && !det.error && <Loading />}
      {det.error && <ErrorBox error={det.error} retry={det.reload} />}
      {d && !why && d.only_key && <OnlyKey checked={keySaved} onChange={setKeySaved} />}
      {d && why && (
        <Banner level="info" title="This computer cannot be blocked">
          {why} You can remove it. It can ask to connect again, and someone has to approve that.
          {needsKey(d) && (
            <>
              {" "}
              <SetUpBlocking />
            </>
          )}
        </Banner>
      )}
      {d && !why && (
        <div class="stack" data-testid="block-dialog">
          <p class="wrapany">{d.name} stops syncing at once and cannot be connected again, by anybody.</p>
          {groups.map(
            ([title, list]) =>
              list.length > 0 && (
                <fieldset class="picks" key={title}>
                  <legend>{title}</legend>
                  {list.map((s) => (
                    <SameRow key={s.id} s={s} of={s.of} checked={also.has(s.id)} onChange={toggle(s.id)} />
                  ))}
                </fieldset>
              ),
          )}
          {d.same.length === 0 && <p class="muted small">No other computer on this server has any of its parts.</p>}
          <details class="howsure">
            <summary>How sure is a block?</summary>
            <p class="muted small">
              It recognises the computer by its hardware ({partsText(d.parts)}). The bookmarks and passwords already on it stay there. If it also starts another system, do not count on the block covering that one
              unless it is listed and ticked above. A person with enough skill, or with an older foxsync, can get around a block. The lock that counts is that every new computer needs approval.
            </p>
          </details>
          <label class="field">
            Reason (only administrators see it)
            <input class="input" value={reason} maxLength={500} onInput={(e) => setReason((e.target as HTMLInputElement).value)} />
          </label>
          {own && (
            <label class="pick-row warn-row">
              <input type="checkbox" checked={sure} onChange={(e) => setSure((e.target as HTMLInputElement).checked)} />
              <span>
                <strong>This is in your own account.</strong> It may be the computer you are using now. Block it anyway.
              </span>
            </label>
          )}
          {a.error && <ErrorBox error={a.error} what="Could not block" />}
        </div>
      )}
    </Dialog>
  );
}

export function UnblockDialog({ d, others, onClose, onDone }: { d: AdminDevice; others: { id: string; name: string }[]; onClose: () => void; onDone: () => void }) {
  const a = useAction();
  const [round, setRound] = useState(0);
  const [also, setAlso] = useState<Set<string>>(new Set());
  return (
    <Dialog
      title={`Unblock "${d.name}"?`}
      onClose={() => !a.busy && onClose()}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            Cancel
          </button>
          <HoldButton
            key={round}
            label="Hold to unblock"
            busyLabel="Unblocking…"
            onDone={async () => {
              const r = await a.run(() => remote().admin.unblockDevice(d.id, [...also]));
              if (!r) return setRound((n) => n + 1);
              const still = r.still_blocked_by.map((x) => x.name).join(", ");
              toast(still ? `${d.name} is unblocked, but the block of ${still} still refuses it.` : `${d.name} is unblocked.`, !!still);
              onDone();
              onClose();
            }}
          />
        </>
      }
    >
      <div class="stack">
        <p>It may then ask to connect again, and someone has to approve that. It stays removed until then.</p>
        {others.length > 0 && (
          <fieldset class="picks">
            <legend>These blocks refuse the same hardware. It stays refused while one of them is left.</legend>
            {others.map((o) => (
              <label class="pick-row" key={o.id}>
                <input
                  type="checkbox"
                  checked={also.has(o.id)}
                  onChange={(e) => {
                    const next = new Set(also);
                    if ((e.target as HTMLInputElement).checked) next.add(o.id);
                    else next.delete(o.id);
                    setAlso(next);
                  }}
                />
                <span>
                  Unblock <strong>{o.name}</strong> too
                </span>
              </label>
            ))}
          </fieldset>
        )}
        {a.error && <ErrorBox error={a.error} what="Could not unblock" />}
      </div>
    </Dialog>
  );
}
