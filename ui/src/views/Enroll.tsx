import { useEffect, useState } from "preact/hooks";
import { ENROLL_CODE_MINUTES, OPEN_APP, fingerprint, webAppUrl } from "../format";
import { backend, go, isAdmin, isLocal, local, refresh, remote, session, toast, useAsync } from "../store";
import type { EnrollPreview } from "../types";
import { Banner, CommandBox, ErrorBox, PageHead, Spinner, Time, useAction } from "../ui";

/** "NO" -> "Norway" (falls back to the two letters). */
function countryName(cc: string | null): string {
  if (!cc) return "unknown";
  try {
    return new Intl.DisplayNames(["en"], { type: "region" }).of(cc) ?? cc;
  } catch {
    return cc;
  }
}

type Preview = { state: "idle" | "loading" | "none" } | { state: "ok"; data: EnrollPreview } | { state: "error"; error: Error };

/** The page `verify_url` (<origin>/app/#/enroll) lands on: approve a device by its code, after seeing what is behind it. */
export function Enroll({ code: initial }: { code: string }) {
  // only admins can list pending codes (a convenience: pick one instead of typing it)
  const pending = useAsync(async () => (isAdmin() ? remote().admin.enrollments() : []), []);
  const list = pending.data ?? [];
  const [code, setCode] = useState(initial.toUpperCase());
  const a = useAction();
  const [result, setResult] = useState<null | { approved: boolean; name: string }>(null);
  const [pv, setPv] = useState<Preview>({ state: "idle" });
  // the computer's own page has no approving: it links to the website of its server
  const st = useAsync(async () => (isLocal() ? local().status() : null), []);
  const webEnroll = webAppUrl(st.data?.server, "/enroll");
  const norm = code.toUpperCase().replace(/[^A-Z0-9]/g, "");
  const pretty = norm.length === 8 ? norm.slice(0, 4) + "-" + norm.slice(4) : code.toUpperCase();
  useEffect(() => {
    setCode(initial.toUpperCase());
    setResult(null);
  }, [initial]);
  // Look the code up as soon as all eight characters are there (never earlier: every wrong code counts against a limit).
  useEffect(() => {
    if (!backend.canAdmin || norm.length !== 8) {
      setPv({ state: "idle" });
      return;
    }
    let dead = false;
    setPv({ state: "loading" });
    remote()
      .previewEnrollment(pretty)
      .then((data) => {
        if (dead) return;
        setPv({ state: "ok", data });
        if (data.blocked) pending.reload(); // it was turned away just now
      })
      .catch((e: Error & { code?: string }) => {
        if (dead) return;
        setPv(e.code === "no_pending_enrollment" ? { state: "none" } : { state: "error", error: e });
      });
    return () => {
      dead = true;
    };
  }, [norm]);
  if (!backend.canAdmin)
    return (
      <>
        <PageHead title="Approve a device" />
        <Banner level="info" title="Approve devices in the web app">
          Approving needs your Cloudflare Access login.{" "}
          {webEnroll ? (
            <a href={webEnroll} target="_blank" rel="noopener">
              Approve a device in the web app
            </a>
          ) : (
            "Open Devices in the web app."
          )}
        </Banner>
      </>
    );
  if (pv.state === "ok" && pv.data.blocked)
    return (
      <>
        <PageHead title="Approve a new device" crumbs={[{ label: "Devices", href: "#/devices" }, { label: "Approve a device" }]} />
        <div class="card pad stack" style="max-width:560px" data-testid="enroll-blocked">
          <Banner level="bad" title="An administrator has blocked this computer. It cannot be connected.">
            “{pv.data.name}” was turned away. Nothing was added to your account. If you think this is a mistake, ask your administrator, and give them the code{" "}
            <strong class="mono">{pv.data.user_code}</strong> and the time.
          </Banner>
          <div class="row">
            <button class="btn primary" onClick={() => (setCode(""), go("/devices"))}>
              Close
            </button>
          </div>
        </div>
      </>
    );
  const ready = pv.state === "ok";
  const decide = async (approve: boolean) => {
    const r = await a.run(async () => {
      await (approve ? remote().approve(pretty) : remote().deny(pretty));
      await refresh();
      pending.reload();
      return { approved: approve, name: pv.state === "ok" ? pv.data.name : "The device" };
    });
    if (r) {
      setResult(r);
      toast(r.approved ? "Approved" : "Denied");
    }
  };
  if (result)
    return (
      <>
        <PageHead title={result.approved ? "Device approved" : "Device denied"} />
        <Banner level={result.approved ? "ok" : "info"} title={result.approved ? `${result.name} can now finish enrolling` : "That enrollment was refused"}>
          {result.approved ? (
            <>
              It is now part of your account. The setup page on that computer continues by itself within a few seconds. If your account already has data, that computer also needs the encryption key: it asks for the recovery key, or you share the key from a computer that is already unlocked ({OPEN_APP} there, then <a href="#/devices">Devices</a>, Share key).
            </>
          ) : (
            "It cannot join. To try again, press Get a new code on that computer (command: foxsync enroll)."
          )}
        </Banner>
        <p style="margin-top:16px">
          <button class="btn primary" onClick={() => go("/devices")}>
            Go to Devices
          </button>{" "}
          <button class="btn" onClick={() => (setResult(null), setCode(""))}>
            Approve another
          </button>
        </p>
      </>
    );
  return (
    <>
      <PageHead title="Approve a new device" crumbs={[{ label: "Devices", href: "#/devices" }, { label: "Approve a device" }]} sub="Type the code shown on the new computer's setup page (command: foxsync enroll prints it)." />
      <div class="card pad stack" style="max-width:560px">
        <label class="field">
          Code
          <input
            class="input mono"
            value={code}
            maxLength={9}
            autofocus
            autocomplete="off"
            spellcheck={false}
            placeholder="ABCD-2345"
            onInput={(e) => setCode((e.target as HTMLInputElement).value)}
            aria-describedby="code-hint"
          />
          <div class="hint" id="code-hint">
            Eight letters and digits, like ABCD-2345. It is valid for {ENROLL_CODE_MINUTES} minutes.
          </div>
        </label>
        {pv.state === "loading" && (
          <p class="muted">
            <Spinner label="Looking up the code" /> Looking up the code…
          </p>
        )}
        {pv.state === "ok" && (
          <Banner level="info" title={`"${pv.data.name}" is asking to join`}>
            <dl class="kv" data-testid="enroll-preview">
              <dt>Device name</dt>
              <dd>{pv.data.name}</dd>
              <dt>Asked</dt>
              <dd>
                <Time ms={pv.data.created_at} />
              </dd>
              <dt>From</dt>
              <dd>{countryName(pv.data.country)}</dd>
              <dt>Key fingerprint</dt>
              <dd>
                <code data-testid="enroll-fingerprint">{pv.data.fingerprint}</code>
              </dd>
              <dt>Code</dt>
              <dd>
                <strong>{pv.data.user_code}</strong>
              </dd>
            </dl>
            <p style="margin-top:8px">
              Approve only if you just started foxsync on that computer and the fingerprint above is exactly what that computer shows. Once it has the encryption key, it can read everything in your account. If you do not recognise it, press Deny.
            </p>
          </Banner>
        )}
        {pv.state === "ok" && pv.data.warning === "blocks_off" && (
          <Banner level="warn" title="Blocked computers are not recognised right now">
            This server cannot check its blocks at the moment. Approve only a computer you know, and tell your administrator.
          </Banner>
        )}
        {pv.state === "ok" && pv.data.warning === "no_hardware" && (
          <Banner level="warn" title="This computer did not send a hardware id">
            It cannot be checked against blocked computers. That is normal for a virtual machine or an older foxsync.
          </Banner>
        )}
        {pv.state === "none" && (
          <Banner level="warn" title="No pending device has that code">
            It may have expired ({ENROLL_CODE_MINUTES} minutes), been approved already, or be mistyped. The setup page on that computer shows a new code by itself or with Get a new code.
          </Banner>
        )}
        {pv.state === "error" && <ErrorBox error={pv.error} what="Could not look up that code" />}
        {/* an administrator handles other people's codes too: whose account this joins must not be missed */}
        {pv.state === "ok" && isAdmin() && (
          <Banner level="warn" title={`This connects ${pv.data.name} to your own account, ${session()?.email}.`}>
            <span data-testid="own-account">Somebody else's computer? Do not approve it. Ask them to open this page, sign in and type the code.</span>
          </Banner>
        )}
        <div class="row">
          <button class="btn primary" disabled={!ready || a.busy} onClick={() => decide(true)}>
            {a.busy && <Spinner />} {isAdmin() ? "Approve for my account" : "Approve"}
          </button>
          <button class="btn danger" disabled={!ready || a.busy} onClick={() => decide(false)}>
            Deny
          </button>
        </div>
        {a.error && <ErrorBox error={a.error} what="Could not complete that" />}
      </div>
      {isAdmin() && (
        <section class="block">
          <header>
            <h2>Waiting right now</h2>
            <span class="sub">Every pending code on the server (administrators only)</span>
          </header>
          {list.length === 0 ? (
            <p class="muted">
              Nothing is waiting. A code appears on the setup page of a new computer once foxsync is installed on it (<a href="#/devices">Devices</a> has the install command). On a computer without a screen, run:
              <CommandBox cmd={`foxsync enroll --server ${location.origin}`} what="enroll command" />
            </p>
          ) : (
            <ul>
              {list.map((e) => (
                <li key={e.user_code}>
                  <button class="btn sm" onClick={() => setCode(e.user_code)}>
                    {e.user_code}
                  </button>{" "}
                  {e.name} <span class="muted small">{fingerprint(e.pubkey)}</span>
                </li>
              ))}
            </ul>
          )}
        </section>
      )}
    </>
  );
}
