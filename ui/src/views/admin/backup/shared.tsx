// What the three backup pages share: what a change would delete before it is saved, the changes that can still be
// cancelled, and the number fields of the rules.
import { useEffect, useRef, useState } from "preact/hooks";
import type { BackupChange, Confirm, PendingChange, Preview, Rules, Saved } from "../../../adminapi/backup";
import { ApiError } from "../../../backend";
import { quotaBytes } from "../../../errors";
import { localTime, plural } from "../../../format";
import { remote, toast, useAsync } from "../../../store";
import { ErrorBox, HoldButton, Spinner, holdFocus } from "../../../ui";
import { Refusal, refusalOf, type Refused } from "../refusal";
import { FIELDS, deletes, impactSentence, rulesSentence, type Impact } from "./words";

export const adm = () => remote().admin;

/** A profile that loses versions. */
type Lost = { id: string; name: string; owner: string; versions: number; bytes: number };
type Counting = { state: "counting"; done: number; total: number } | { state: "done"; impact: Impact; lost: Lost[]; shown: { confirm: string } } | { state: "failed"; error: Error };

/** Ask the server what `change` would delete: the accounts five at a time, two requests at once. */
function useImpact(change: BackupChange | null): [Counting | null, () => void] {
  const [c, set] = useState<Counting | null>(null);
  const [again, setAgain] = useState(0);
  const seq = useRef(0);
  const key = change === null ? null : JSON.stringify(change);
  useEffect(() => {
    const my = ++seq.current;
    if (key === null) return set(null);
    set({ state: "counting", done: 0, total: 0 });
    const wanted = JSON.parse(key) as BackupChange;
    const run = async () => {
      const first: Preview = await adm().previewChange(wanted);
      const { affected: ids, tightens, confirm, orphans } = first;
      const shown = { confirm };
      const impact: Impact = { versions: orphans?.new_versions ?? 0, profiles: orphans?.new_profiles ?? 0, bytes: orphans?.new_bytes ?? 0, lower: tightens };
      const lost: Lost[] = [];
      let next = 0;
      let done = 0;
      const worker = async () => {
        while (next < ids.length && my === seq.current) {
          const five = ids.slice(next, (next += 5));
          for (const a of await adm().countChange(wanted, five)) {
            impact.versions += a.new_versions;
            impact.profiles += a.new_profiles;
            impact.bytes += a.new_bytes;
            for (const x of a.profiles ?? []) lost.push({ id: x.id, name: x.name, owner: a.name, versions: x.new_versions, bytes: x.new_bytes });
          }
          done += five.length;
          if (my === seq.current) set({ state: "counting", done, total: ids.length });
        }
      };
      await Promise.all([worker(), worker()]);
      if (my === seq.current) set({ state: "done", impact, lost: lost.sort((a, b) => b.versions - a.versions), shown });
    };
    const t = setTimeout(() => run().catch((error: Error) => my === seq.current && set({ state: "failed", error })), 300);
    return () => clearTimeout(t);
  }, [key, again]);
  return [c, () => setAgain((n) => n + 1)];
}

/**
 * What a change would delete, and the button that saves it. A change that deletes more needs the button held for three
 * seconds; save stays off until the count is finished.
 */
export function Review({ change, onSave, label, alwaysHold, keeps, testid = "review" }: {
  change: BackupChange | null;
  onSave: (confirm: Confirm) => Promise<Saved | void>;
  label: string;
  alwaysHold?: boolean;
  /** the rules the profiles concerned follow afterwards, when the change itself does not say them */
  keeps?: Rules;
  testid?: string;
}) {
  const [c, recount] = useImpact(change);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  /** the server says it deletes, although the count did not */
  const [forced, setForced] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const key = JSON.stringify(change);
  useEffect(() => {
    setForced(false);
    setError(null);
  }, [key]);

  const impact = c?.state === "done" ? c.impact : null;
  const lost = c?.state === "done" ? c.lost : [];
  const rules = keeps ?? (change?.kind === "group" ? change.rules : change?.kind === "default" ? change.default : undefined);
  const dangerous = forced || (impact !== null && deletes(impact));
  const save = async (accept: boolean) => {
    setBusy(true);
    setError(null);
    try {
      await onSave({ ...(c?.state === "done" ? c.shown : {}), accept_deletions: accept });
    } catch (e) {
      const code = e instanceof ApiError ? e.code : "";
      // more would go than was shown, or somebody saved in between: count again and show the new numbers
      if (code === "would_delete" || code === "changed_meanwhile") recount();
      if (code === "would_delete") setForced(true);
      else setError(e as Error);
    }
    setBusy(false);
    setAttempt((n) => n + 1);
  };
  return (
    <div class="review" data-testid={testid}>
      {c?.state === "counting" && (
        <p class="muted">
          <Spinner label="Counting" /> {c.total ? `Checking ${c.done} of ${c.total} accounts…` : "Counting what this would delete…"}
        </p>
      )}
      {c?.state === "failed" && <ErrorBox error={c.error} retry={recount} what="Could not count what this would delete, so it cannot be saved yet" />}
      {impact && (
        <p class={dangerous ? "impact bad" : "impact"} role="status" data-testid={`${testid}-impact`}>
          {forced && !deletes(impact) ? "This can delete old versions, not before tomorrow." : impactSentence(impact)}
        </p>
      )}
      {impact && lost.length > 0 && (
        <details class="more" data-testid={`${testid}-profiles`}>
          <summary>Show which profiles</summary>
          <ul>
            {lost.map((x) => (
              <li key={x.id} class="wrapany">
                {x.name} of {x.owner}: {plural(x.versions, "version")}, {quotaBytes(x.bytes)}
              </li>
            ))}
          </ul>
        </details>
      )}
      {impact && dangerous && (
        <p data-testid={`${testid}-keeps`}>
          {rules && rulesSentence(rules) !== "Keeps every version." && <>Each {rulesSentence(rules).replace(/^Keeps (the )?/, "keeps its ")} </>}
          {impact.versions > 0 ? "Older ones are" : "Later versions are"} deleted from {localTime(Date.now() + 86_400_000)}. Until then you can cancel this on the Backup pages.
        </p>
      )}
      {error && <ErrorBox error={error} what="Could not save" />}
      <div class="row">
        {dangerous || alwaysHold ? (
          c?.state === "done" && <HoldButton key={attempt} label={`Hold to ${label.toLowerCase()}`} busyLabel="Saving…" onDone={() => void save(true)} />
        ) : (
          <button type="button" class="btn primary" disabled={c?.state !== "done" || busy} onClick={() => void save(false)}>
            {busy && <Spinner />} {label}
          </button>
        )}
      </div>
    </div>
  );
}

const WHAT: Record<string, (name: string) => string> = {
  "retention.update": () => "The default settings were changed",
  "backup.group.update": (n) => `The group “${n}” was changed`,
  "backup.group.members": (n) => `The members of the group “${n}” were changed`,
  "backup.group.delete": (n) => `The group “${n}” was deleted`,
  "account.quota": (n) => `The storage limit of “${n}” was lowered`,
  "account.merge": (n) => `Accounts were merged: ${n}`,
};

/** "the change to “Shop floor”", or to what has no name of its own. */
const theChange = (p: PendingChange) => (p.action !== "retention.update" && p.name ? `the change to “${p.name}”` : "the change to the default settings");

/** What is true again after a cancellation, naming it. */
function cancelledWords(p: PendingChange): string {
  const g = `“${p.name}”`;
  if (p.action === "backup.group.members") {
    const some = (n: number | undefined, one: string, many: string) => (n ? (n === 1 ? `The ${one} is` : `The ${n} ${many} are`) : "");
    const out = [some(p.added_profiles, "profile", "profiles"), some(p.added_accounts, "account", "accounts")].filter(Boolean);
    if (out.length === 1) return `Cancelled. ${out[0]} out of ${g} again and keep${out[0]!.endsWith(" is") ? "s its" : " their"} earlier settings.`;
    return `Cancelled. ${g} has its earlier members again.`;
  }
  if (p.action === "backup.group.update") return `Cancelled. ${g} has its earlier settings again.`;
  if (p.action === "backup.group.delete") return `Cancelled. The group ${g} is back.`;
  if (p.action === "account.quota") return `Cancelled. ${g} has the earlier storage limit again.`;
  return "Cancelled. The earlier settings apply again.";
}

/**
 * The button that takes one waiting change back. Taking back can itself delete more; the server then says so and the
 * button has to be held.
 */
export function CancelChange({ p, label, onDone }: { p: PendingChange; label: string; onDone: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const [ask, setAsk] = useState<Refused | null>(null);
  const cancel = async (confirm: Confirm, from?: EventTarget | null) => {
    // the button goes away with its line: the keyboard stays near
    const back = from instanceof Element ? holdFocus(from) : null;
    setBusy(true);
    setError(null);
    try {
      await adm().cancelChange(p.id, confirm);
      setAsk(null);
      toast(cancelledWords(p));
      onDone();
      back?.();
    } catch (e) {
      const r = refusalOf(e, ask);
      if (r) setAsk(r);
      else setError(e as Error);
    }
    setBusy(false);
  };
  return (
    <>
      {ask ? (
        <Refusal refused={ask} label="Hold to cancel anyway" back="Keep the change" onConfirm={(c) => void cancel(c)} onBack={() => setAsk(null)} />
      ) : (
        <button type="button" class="btn" disabled={busy} onClick={(e) => void cancel({ accept_deletions: false }, e.currentTarget)}>
          {busy && <Spinner />} {label}
        </button>
      )}
      {error && <ErrorBox error={error} what="Could not cancel the change" />}
    </>
  );
}

/**
 * For a day after a change that deletes more: one closed tile that says how many can still be cancelled. With `only`
 * (a group's page) the changes of that group. A cancellation is said quietly and has no button: pressing it would
 * delete again.
 */
export function Pending({ tick, only, onCancelled }: { tick: number; only?: string; onCancelled: () => void }) {
  const [round, setRound] = useState(0);
  const q = useAsync(() => adm().pendingChanges(), [tick, round]);
  const mine = (q.data ?? []).filter((p) => !only || p.groups?.includes(only));
  const can = mine.filter((p) => p.can_cancel);
  const done = () => {
    setRound((n) => n + 1);
    onCancelled();
  };
  return (
    <>
      {q.error && <ErrorBox error={q.error} retry={q.reload} what="Could not look for changes that can be cancelled" />}
      {can.length > 0 && (
        <details class="card pending" data-testid="pending-changes">
          <summary>{can.length === 1 ? "1 change can still be cancelled" : `${can.length} changes can still be cancelled`}</summary>
          {can.map((p) => (
            <div class="pending-one" key={p.id} data-testid="pending-change">
              <p>
                <strong>{(WHAT[p.action] ?? ((n: string) => (n ? `A change to “${n}”` : "A change to the backup settings")))(p.name)}</strong> <span class="muted small wrapany">by {p.actor}</span>
              </p>
              <p>
                Old versions are deleted from {localTime(p.until)}. Until then nothing extra is deleted.
              </p>
              <CancelChange p={p} label={"Cancel " + theChange(p)} onDone={done} />
            </div>
          ))}
        </details>
      )}
      {mine
        .filter((p) => !p.can_cancel)
        .map((p) =>
          p.cancellation ? (
            <p class="muted small" key={p.id} data-testid="cancelled-change" role="status">
              Cancelled: {theChange(p)}. {p.deletes ? `Going back deletes old versions from ${localTime(p.until)}.` : "Nothing is deleted because of it."}
            </p>
          ) : (
            <p class="muted small" key={p.id} data-testid="merge-change">
              {(WHAT[p.action] ?? (() => "A change waits"))(p.name)}. Old versions are deleted from {localTime(p.until)}. A merge cannot be cancelled; to keep more, give the account looser settings before then.
            </p>
          ),
        )}
    </>
  );
}

export type RuleText = Record<keyof Rules, string>;
export const ruleText = (r: Rules) => Object.fromEntries(FIELDS.map(([k]) => [k, String(r[k])])) as RuleText;

/** The typed numbers as rules, or the label of the first field that is no whole number from 0 to 1000. */
export function parseRules(t: RuleText): Rules | string {
  const out = {} as Rules;
  for (const [k, label] of FIELDS) {
    const n = Number(t[k]);
    if (t[k].trim() === "" || !Number.isInteger(n) || n < 0 || n > 1000) return `${label}: enter a whole number from 0 to 1000 (0 switches it off).`;
    out[k] = n;
  }
  return out;
}

/** The six number fields with what they mean in a sentence below. */
export function RuleFields({ value, onChange, prefix }: { value: RuleText; onChange: (v: RuleText) => void; prefix: string }) {
  const parsed = parseRules(value);
  return (
    <>
      <div class="bk-rules">
        {FIELDS.map(([k, , one, many]) => (
          // each line reads as a sentence: "Then one an hour, for [24] hours"
          <label class="bk-rule" key={k}>
            <span>{k === "keep_last" ? "Keep the newest" : `Then one ${one === "hour" ? "an" : "a"} ${one}, for`}</span>
            <input class="input" type="number" inputMode="numeric" min={0} max={1000} step={1} data-testid={`${prefix}-${k}`} value={value[k]} onInput={(e) => onChange({ ...value, [k]: (e.target as HTMLInputElement).value })} />
            <span>{many}</span>
          </label>
        ))}
      </div>
      {typeof parsed === "string" ? (
        <p class="impact bad" role="alert">
          {parsed}
        </p>
      ) : (
        <p data-testid={`${prefix}-sentence`}>
          {rulesSentence(parsed)} <span class="muted small">0 = off; the newest version is always kept.</span>
        </p>
      )}
    </>
  );
}
