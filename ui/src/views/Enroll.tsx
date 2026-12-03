import { useEffect, useState } from "preact/hooks";
import { fingerprint } from "../format";
import { backend, go, isAdmin, refresh, remote, toast, useAsync } from "../store";
import { Banner, Empty, ErrorBox, PageHead, Spinner, Time, useAction } from "../ui";

/** The page `verify_url` (<origin>/app/#/enroll) lands on: approve a device by its code. */
export function Enroll({ code: initial }: { code: string }) {
  // only admins can list pending codes (to show the device's name and key fingerprint before approving)
  const pending = useAsync(async () => (isAdmin() ? remote().admin.enrollments() : []), []);
  const list = pending.data ?? [];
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
  const cannot = norm.length !== 8 || (isAdmin() && !pending.loading && !list.some((e) => e.user_code === pretty));
  const match = list.find((e) => e.user_code === pretty);
  const decide = async (approve: boolean) => {
    const r = await a.run(async () => {
      await (approve ? remote().approve(pretty) : remote().deny(pretty));
      await refresh();
      pending.reload();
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
              It is now part of your account. Its terminal continues by itself within a few seconds. If your account already has data, that device also needs the encryption key: it asks for the recovery key, or you share the key from a computer that is already unlocked (<code>foxsync ui</code> → Devices → Share key).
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
      <PageHead title="Approve a new device" crumbs={[{ label: "Devices", href: "#/devices" }, { label: "Approve a device" }]} sub="Type the code shown on the new computer's setup screen (or printed by foxsync enroll)." />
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
        ) : isAdmin() && norm.length === 8 && !pending.loading ? (
          <Banner level="warn" title="No pending device has that code">
            It may have expired (15 minutes), been approved already, or be mistyped. Run foxsync enroll again if needed.
          </Banner>
        ) : norm.length === 8 ? (
          <Banner level="info" title={`Code ${pretty}`}>
            Approve only if exactly this code is shown in the terminal of a computer you are setting up right now. The device joins your own account and, once it has the encryption key, can read everything in it.
          </Banner>
        ) : null}
        <div class="row">
          <button class="btn primary" disabled={cannot || a.busy} onClick={() => decide(true)}>
            {a.busy && <Spinner />} Approve
          </button>
          <button class="btn danger" disabled={cannot || a.busy} onClick={() => decide(false)}>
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
            <Empty title="No pending enrollments">
              <p>
                Run <code>foxsync enroll --server {location.origin}</code> on the new computer.
              </p>
            </Empty>
          ) : (
            <ul>
              {list.map((e) => (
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
      )}
    </>
  );
}
