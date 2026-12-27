import { remote, toast } from "../store";
import type { Session } from "../types";
import { Banner, ErrorBox, IconFox, PageHead, PrivacyLine, SignOut, Spinner, useAction } from "../ui";

/** Shown to a signed-in identity that has no (usable) account: ask for access, or see why it is blocked. */
export function SignupPanel({ session, reload }: { session: Session; reload: () => void }) {
  const a = useAction();
  const ask = async () => {
    const ok = await a.run(async () => {
      await remote().signup();
      return true;
    });
    if (ok) {
      toast("Request sent to the administrators.");
      reload();
    }
  };
  if (session.account?.disabled)
    return (
      <>
        <PageHead title="This account is disabled" />
        <Banner level="bad" title={`The account "${session.account.name}" was disabled by an administrator`}>
          Nothing syncs and nothing can be changed until an administrator enables it again. Your data is not deleted. You are signed in as <strong>{session.email}</strong>.
        </Banner>
        <p style="margin-top:12px">
          <button class="btn" onClick={reload}>
            Check again
          </button>
        </p>
      </>
    );
  return (
    <>
      <PageHead title={session.signup === "pending" ? "Waiting for approval" : "Request access"} sub={<>Signed in as <strong>{session.email}</strong></>} />
      {session.signup === "pending" ? (
        <>
          <Banner level="info" title="Your request is waiting for an administrator">
            You can close this page. When it is approved, reload it and your account is ready.
          </Banner>
          <p style="margin-top:12px">
            <button class="btn" onClick={reload}>
              Check again
            </button>
          </p>
        </>
      ) : (
        <div class="card pad stack" style="max-width:560px">
          {session.signup === "denied" && (
            <Banner level="warn" title="Your last request was denied">
              You can ask again 24 hours after the decision. If an administrator approves it after all, you get in at once: <button class="btn sm" onClick={reload}>Check again</button>
            </Banner>
          )}
          <p>
            foxsync keeps your Firefox and Waterfox profiles in sync, end-to-end encrypted. This email has no account yet. Ask the administrators to create one for you, or to attach this email to an existing account.
          </p>
          <p class="muted small">
            Were you invited? An invitation is for one address and ends after 30 days. If it was sent to another address than {session.email}, <a href="/cdn-cgi/access/logout">sign out</a> and sign in
            with that one.
          </p>
          <p class="muted small">If you used foxsync before and a computer of yours still syncs, tell the administrator, so that this email is attached to that account again instead of getting a new one.</p>
          <div>
            <button class="btn primary" disabled={a.busy} onClick={ask}>
              {a.busy && <Spinner />} {session.signup === "denied" ? "Request access again" : "Request access"}
            </button>
          </div>
          {a.error && <ErrorBox error={a.error} what="Could not send the request" />}
        </div>
      )}
      <PrivacyLine />
    </>
  );
}

/** Whole-page version for people who are not admins (no navigation to show). */
export function SignupScreen({ session, reload }: { session: Session; reload: () => void }) {
  return (
    <div class="main" style="max-width:640px;margin:0 auto">
      <div class="topbar" style="display:flex;margin:-24px calc(-1 * clamp(16px, 3vw, 36px)) 20px">
        <IconFox /> foxsync
        <span class="right">
          <SignOut class="sm" />
        </span>
      </div>
      <SignupPanel session={session} reload={reload} />
    </div>
  );
}
