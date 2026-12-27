import { useEffect, useState } from "preact/hooks";
import { ENROLL_CODE_MINUTES, fingerprint, webAppUrl } from "../format";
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
        <PageHead title="Approve a computer" />
        <Banner level="info" title="Approve computers on the website">
          Approving needs your Cloudflare Access login.{" "}
          {webEnroll ? (
            <a href={webEnroll} target="_blank" rel="noopener">
              Approve a computer on the website
            </a>
          ) : (
            "Open Computers on the website."
          )}
        </Banner>
      </>
    );
  if (pv.state === "ok" && pv.data.blocked)
    return (
      <>
        <PageHead title="Approve a new computer" crumbs={[{ label: "Computers", href: "#/devices" }, { label: "Approve a computer" }]} />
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
  // the link already holds the code: one question, no field
  const linked = !!initial && norm === initial.toUpperCase().replace(/[^A-Z0-9]/g, "") && (pv.state === "ok" || pv.state === "loading");
  const decide = async (approve: boolean) => {
    const r = await a.run(async () => {
      await (approve ? remote().approve(pretty) : remote().deny(pretty));
      await refresh();
      pending.reload();
      return { approved: approve, name: pv.state === "ok" ? pv.data.name : "The computer" };
    });
    if (r) {
      setResult(r);
      toast(r.approved ? "Connected" : "Refused");
    }
  };
  if (result)
    return (
      <>
        <PageHead title={result.approved ? "Computer connected" : "Computer refused"} />
        <Banner level={result.approved ? "ok" : "info"} title={result.approved ? `${result.name} is connected.` : `${result.name} was not connected.`}>
          {result.approved ? "Go back to it: the setup continues there by itself." : "It cannot connect. To try again, press Get a new code on that computer."}
        </Banner>
        <p style="margin-top:16px">
          <button class="btn primary" onClick={() => go("/devices")}>
            Go to Computers
          </button>{" "}
          <button class="btn" onClick={() => (setResult(null), setCode(""))}>
            Approve another
          </button>
        </p>
      </>
    );
  return (
    <>
      <PageHead
        title={linked ? "Is this your computer?" : "Approve a new computer"}
        crumbs={[{ label: "Computers", href: "#/devices" }, { label: "Approve a computer" }]}
        sub={linked ? undefined : "Type the code shown on the new computer's setup page."}
      />
      <div class="card pad stack" style="max-width:560px">
        {!linked && (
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
        )}
        {pv.state === "loading" && (
          <p class="muted">
            <Spinner label="Looking up the code" /> Looking up the code…
          </p>
        )}
        {pv.state === "ok" && (
          <div data-testid="enroll-preview">
            <p class="ask">
              <strong>{pv.data.name}</strong>, asked <Time ms={pv.data.created_at} /> from {countryName(pv.data.country)}, code <strong class="mono nowrap">{pv.data.user_code}</strong>. The same code must be on its screen.
            </p>
            <p class="muted small">Say yes only if you just started foxsync on that computer. Once it has your key, it can read everything in your account.</p>
            <details class="small">
              <summary>Details</summary>
              <dl class="kv">
                <dt>From</dt>
                <dd>{countryName(pv.data.country)}</dd>
                <dt>Its own code</dt>
                <dd>
                  <code data-testid="enroll-fingerprint">{pv.data.fingerprint}</code>
                </dd>
              </dl>
            </details>
          </div>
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
          <Banner level="warn" title="No computer waiting for approval has that code">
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
          <button class="btn primary big" disabled={!ready || a.busy} onClick={() => decide(true)}>
            {a.busy && <Spinner />} {isAdmin() ? "Yes, connect it to my account" : "Yes, connect it"}
          </button>
          <button class="btn danger big" disabled={!ready || a.busy} onClick={() => decide(false)}>
            No, refuse
          </button>
        </div>
        {a.error && <ErrorBox error={a.error} what="Could not complete that" />}
      </div>
      {isAdmin() && (
        <section class="block">
          <header>
            <h2>Waiting right now</h2>
            <span class="sub">Every computer waiting for approval on the server (administrators only)</span>
          </header>
          {list.length === 0 ? (
            <p class="muted">
              Nothing is waiting. A code appears on the setup page of a new computer once foxsync is installed on it (<a href="#/devices">Computers</a> has the install command). On a computer without a screen, run:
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
