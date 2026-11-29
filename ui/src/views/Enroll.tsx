import { useEffect, useState } from "preact/hooks";
import { fingerprint } from "../format";
import { backend, go, refresh, remote, toast, useOverview } from "../store";
import { Banner, Empty, ErrorBox, PageHead, Spinner, Time, useAction } from "../ui";

/** The page `verify_url` (<origin>/app/#/enroll) lands on: approve a device by its code. */
export function Enroll({ code: initial }: { code: string }) {
  const { data: ov } = useOverview();
  const [code, setCode] = useState(initial.toUpperCase());
  const a = useAction();
  const [result, setResult] = useState<null | { approved: boolean; name: string }>(null);
  useEffect(() => {
    setCode(initial.toUpperCase());
    setResult(null);
  }, [initial]);
  if (!backend.canAdmin)
    return (
      <>
        <PageHead title="Approve a device" />
        <Banner level="info" title="Approve devices in the web app">
          Approving needs your Cloudflare Access login. Open <code>/app/#/enroll</code> on your foxsync server.
        </Banner>
      </>
    );
  const norm = code.toUpperCase().replace(/[^A-Z0-9]/g, "");
  const pretty = norm.length === 8 ? norm.slice(0, 4) + "-" + norm.slice(4) : code.toUpperCase();
  const match = (ov?.enrollments ?? []).find((e) => e.user_code === pretty);
  const decide = async (approve: boolean) => {
    const r = await a.run(async () => {
      await (approve ? remote().approve(pretty) : remote().deny(pretty));
      await refresh();
      return { approved: approve, name: match?.name ?? "The device" };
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
              Its terminal continues by itself within a few seconds. If your account already has data, that device also needs the encryption key: it asks for the recovery key, or you share the key from a computer that is already unlocked (<code>foxsync ui</code> → Devices → Share key).
            </>
          ) : (
            "It cannot join. It can start over with foxsync enroll."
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
      <PageHead title="Approve a new device" sub="Type the code that foxsync enroll printed on the new computer." />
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
            Eight letters and digits, like ABCD-2345. It is valid for 15 minutes.
          </div>
        </label>
        {match ? (
          <Banner level="info" title={`"${match.name}" is asking to join`}>
            Asked <Time ms={match.created_at} />. Its key fingerprint is <code>{fingerprint(match.pubkey)}</code>. Approve only if the code on its screen is exactly <strong>{match.user_code}</strong>.
          </Banner>
        ) : norm.length === 8 ? (
          <Banner level="warn" title="No pending device has that code">
            It may have expired (15 minutes), been approved already, or be mistyped. Run foxsync enroll again if needed.
          </Banner>
        ) : null}
        <div class="row">
          <button class="btn primary" disabled={!match || a.busy} onClick={() => decide(true)}>
            {a.busy && <Spinner />} Approve
          </button>
          <button class="btn danger" disabled={!match || a.busy} onClick={() => decide(false)}>
            Deny
          </button>
        </div>
        {a.error && <ErrorBox error={a.error} what="Could not complete that" />}
      </div>
      <section class="block">
        <header>
          <h2>Waiting right now</h2>
        </header>
        {(ov?.enrollments ?? []).length === 0 ? (
          <Empty title="No pending enrollments">
            <p>
              Run <code>foxsync enroll --server {location.origin}</code> on the new computer.
            </p>
          </Empty>
        ) : (
          <ul>
            {ov!.enrollments.map((e) => (
              <li key={e.user_code}>
                <button class="btn sm" onClick={() => setCode(e.user_code)}>
                  {e.user_code}
                </button>{" "}
                {e.name}
              </li>
            ))}
          </ul>
        )}
      </section>
    </>
  );
}
