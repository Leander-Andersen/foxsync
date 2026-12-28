// "Start foxsync when I sign in" (Windows): asked once, and a switch in Settings. foxsync registers nothing before the
// answer is yes, and never turns back on what was switched off in Windows.
import { local, refresh, toast, useAsync } from "../store";
import type { LocalStatus } from "../types";
import { ErrorBox, useAction } from "../ui";

const WHY = "Then your profiles are kept in sync without you opening foxsync. You see it as the fox icon by the clock.";
const CLOSED = "Nothing syncs while foxsync is closed. Open it from the Start menu when you want to sync.";

function useAnswer(reload?: () => void) {
  const a = useAction();
  const answer = async (on: boolean) => {
    if ((await a.run(async () => (await local().setSignIn(on), true))) !== undefined) {
      toast(on ? "foxsync starts when you sign in." : "foxsync does not start by itself.");
      reload?.();
      await refresh();
    }
  };
  return { a, answer };
}

/** The question, until it is answered. Older installs, which start from a scheduled task, are not asked. */
export function SignInQuestion({ status, reload }: { status: LocalStatus | null | undefined; reload?: () => void }) {
  const { a, answer } = useAnswer(reload);
  const s = status?.sign_in;
  if (!s || s.asked || s.task) return null;
  return (
    <div class="card pad" style="margin-bottom:12px" data-testid="sign-in-question">
      <h3 style="margin-top:0">Start foxsync when I sign in?</h3>
      <p>{WHY}</p>
      {a.error && <ErrorBox error={a.error} />}
      <div class="row">
        <button class="btn primary" data-testid="sign-in-yes" disabled={a.busy} onClick={() => answer(true)}>
          Yes, start it
        </button>
        <button class="btn" data-testid="sign-in-no" disabled={a.busy} onClick={() => answer(false)}>
          No
        </button>
      </div>
      <p class="muted small" style="margin-bottom:0">
        If you say no: {CLOSED.charAt(0).toLowerCase() + CLOSED.slice(1)} You can change this in Settings.
      </p>
    </div>
  );
}

/** The switch in Settings. */
export function SignInSetting({ status }: { status: LocalStatus }) {
  // the status of the page is the one from when the app opened: the switch asks again after every answer
  const now = useAsync(async () => local().status(), []);
  const { a, answer } = useAnswer(now.reload);
  const s = (now.data ?? status).sign_in;
  if (!s) return null;
  return (
    <div style="margin-top:var(--s3)" data-testid="sign-in-setting">
      <label class="row">
        <input
          type="checkbox"
          data-testid="sign-in-switch"
          checked={s.task || s.on}
          disabled={a.busy}
          onChange={(e) => answer((e.target as HTMLInputElement).checked)}
        />{" "}
        Start foxsync when I sign in
      </label>
      {a.error && <ErrorBox error={a.error} />}
      <p class="muted small">
        {s.task
          ? "This computer still starts it from a scheduled task made by an older version. Switching it here replaces that with an ordinary startup app."
          : s.on && s.off_in_windows
            ? "It is switched off in Windows (Settings, Apps, Startup). Switch it on there; foxsync leaves it as you set it."
            : s.on
              ? WHY
              : CLOSED}
      </p>
    </div>
  );
}
