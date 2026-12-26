// What the three backup pages share: what a change would delete before it is saved, the changes that can still be
// cancelled, and the number fields of the rules.
import { useEffect, useRef, useState } from "preact/hooks";
import type { BackupChange, Confirm, PendingChange, Preview, Rules, Saved } from "../../../adminapi/backup";
import { ApiError } from "../../../backend";
import { bytes, plural } from "../../../format";
import { remote, toast, useAsync } from "../../../store";
import { Banner, ErrorBox, HoldButton, Spinner } from "../../../ui";
import { FIELDS, deletes, impactSentence, rulesNumbers, rulesSentence, when, type Impact } from "./words";

export const adm = () => remote().admin;

type Counting = { state: "counting"; done: number; total: number } | { state: "done"; impact: Impact; shown: Record<string, unknown> } | { state: "failed"; error: Error };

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
      const { affected: ids, tightens, check_limit: _, ...shown } = first;
      const impact: Impact = { versions: 0, profiles: 0, bytes: 0, lower: tightens };
      let next = 0;
      let done = 0;
      const worker = async () => {
        while (next < ids.length && my === seq.current) {
          const five = ids.slice(next, (next += 5));
          for (const a of await adm().countChange(wanted, five)) {
            impact.versions += a.new_versions;
            impact.profiles += a.new_profiles;
            impact.bytes += a.new_bytes;
          }
          done += five.length;
          if (my === seq.current) set({ state: "counting", done, total: ids.length });
        }
      };
      await Promise.all([worker(), worker()]);
      if (my === seq.current) set({ state: "done", impact, shown });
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
export function Review({ change, onSave, label, alwaysHold, testid = "review" }: {
  change: BackupChange | null;
  onSave: (confirm: Confirm) => Promise<Saved | void>;
  label: string;
  alwaysHold?: boolean;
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
          {forced && !deletes(impact) ? "This can delete old versions, not before tomorrow. It can be cancelled for a day." : impactSentence(impact)}
          {dangerous && impact && deletes(impact) && " You can cancel it for a day."}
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
};

/** What the server said would go when it refused to take a change back. */
function refusal(extra: Record<string, unknown>): string {
  const num = (...keys: string[]) => keys.map((k) => extra[k]).find((v): v is number => typeof v === "number");
  const versions = num("new_versions", "versions");
  const profiles = num("new_profiles", "profiles");
  const size = num("new_bytes", "bytes");
  if (!versions) return "Cancelling it deletes old versions too, not before tomorrow.";
  return `Cancelling it deletes ${plural(versions, "old version")}${profiles ? ` of ${plural(profiles, "profile")}` : ""}${size ? `, ${bytes(size)}` : ""}, not before ${when(Date.now() + 86_400_000)}.`;
}

/**
 * For a day after a change that deletes more: a line that says so, with the button that takes it back. Taking back can
 * itself delete more; the server then says so and the button has to be held.
 */
export function Pending({ tick, onCancelled }: { tick: number; onCancelled: () => void }) {
  const q = useAsync(() => adm().pendingChanges(), [tick]);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState<Error | null>(null);
  const [ask, setAsk] = useState<{ id: string; extra: Record<string, unknown>; n: number } | null>(null);
  const cancel = async (p: PendingChange, confirm: Confirm) => {
    setBusy(p.id);
    setError(null);
    try {
      await adm().cancelChange(p.id, confirm);
      setAsk(null);
      toast("Change cancelled. The earlier settings apply again.");
      onCancelled();
    } catch (e) {
      if (e instanceof ApiError && e.code === "would_delete") setAsk((a) => ({ id: p.id, extra: e.extra ?? {}, n: (a?.n ?? 0) + 1 }));
      else setError(e as Error);
    }
    setBusy("");
    q.reload();
  };
  return (
    <>
      {error && <ErrorBox error={error} what="Could not cancel the change" />}
      {q.error && <ErrorBox error={q.error} retry={q.reload} what="Could not look for changes that can be cancelled" />}
      {(q.data ?? []).map((p) => (
        <div class="pending" key={p.id} data-testid="pending-change">
          <Banner level="warn" title={(WHAT[p.action] ?? ((n: string) => (n ? `A change to “${n}”` : "A change to the backup settings")))(p.name)}>
            <p>
              By {p.actor}. It makes old versions of {p.accounts === 1 ? "1 account" : `${p.accounts} accounts`} be deleted, from {when(p.until)} at the earliest. Until then the earlier settings go on applying.
            </p>
            {ask?.id === p.id ? (
              <div class="review">
                <p class="impact bad" role="alert">
                  {refusal(ask.extra)}
                </p>
                <HoldButton key={ask.n} label="Hold to cancel anyway" busyLabel="Cancelling…" onDone={() => void cancel(p, { rev: ask.extra.rev, accept_deletions: true })} />{" "}
                <button type="button" class="btn" onClick={() => setAsk(null)}>
                  Keep the change
                </button>
              </div>
            ) : (
              <button type="button" class="btn" disabled={busy !== ""} onClick={() => void cancel(p, { accept_deletions: false })}>
                {busy === p.id && <Spinner />} Cancel this change
              </button>
            )}
          </Banner>
        </div>
      ))}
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
        {FIELDS.map(([k, label]) => (
          <label class="field" key={k}>
            <span class="lbl">{label}</span>
            <input class="input" type="number" inputMode="numeric" min={0} max={1000} step={1} data-testid={`${prefix}-${k}`} value={value[k]} onInput={(e) => onChange({ ...value, [k]: (e.target as HTMLInputElement).value })} />
          </label>
        ))}
      </div>
      {typeof parsed === "string" ? (
        <p class="impact bad" role="alert">
          {parsed}
        </p>
      ) : (
        <p data-testid={`${prefix}-sentence`}>
          {rulesSentence(parsed)} <span class="muted small">({rulesNumbers(parsed)}; 0 = off; the newest version is always kept)</span>
        </p>
      )}
    </>
  );
}
