import { useState } from "preact/hooks";
import { go, local, useAsync } from "../store";
import { Banner, ErrorBox, Loading, PageHead, ProgressLines, Spinner, useAction } from "../ui";

/** The address with the part that says whose it is in bold. */
function HostName({ host, domain }: { host: string; domain?: string }) {
  const at = domain ? host.lastIndexOf(domain) : -1;
  if (!domain || at < 0) return <strong>{host}</strong>;
  return (
    <>
      <span class="muted">{host.slice(0, at)}</span>
      <strong>{domain}</strong>
      <span class="muted">{host.slice(at + domain.length)}</span>
    </>
  );
}

/**
 * The question a foxsync:// link asks, and on a computer where foxsync is installed for everybody the install for this
 * person (`foxsync link`, DESIGN section 102). Nothing is saved or contacted before Connect.
 */
export function ConnectTo({ server, bad }: { server: string; bad: boolean }) {
  const info = useAsync(() => local().connectInfo(server, bad), [server, bad]);
  const a = useAction();
  const [typed, setTyped] = useState("");
  const [lines, setLines] = useState<string[]>([]);
  const [end, setEnd] = useState<"" | "installed" | "cancelled">("");
  if (end)
    return (
      <div class="main" data-testid="connect-end">
        <h1>{end === "installed" ? "foxsync is installed" : "Nothing was installed"}</h1>
        <p style="margin-top:12px">{end === "installed" ? "Go on in the new tab that foxsync opened. You can close this one." : "You can close this tab."}</p>
      </div>
    );
  if (info.error) return <div class="main"><ErrorBox error={info.error} what="foxsync could not read this" /></div>;
  const v = info.data;
  if (!v) return <Loading what="Reading the link…" />;
  const address = v.host || typed.trim();
  const connect = async () => {
    const ok = await a.run(async () => {
      if (v.install) await local().connectInstall(address, (j) => setLines(j.progress));
      else await local().setupStart("https://" + address);
      return true;
    });
    if (!ok) return;
    if (v.install) {
      setEnd("installed");
      void local().shutdown().catch(() => {});
      return;
    }
    go("/");
    location.reload(); // the walkthrough goes on with the approval
  };
  const cancel = () => {
    if (!v.install) return go("/");
    setEnd("cancelled");
    void local().shutdown().catch(() => {});
  };
  const stop = (title: string, text: string) => (
    <Banner level="warn" title={title}>
      <p>{text}</p>
      <p style="margin-top:12px">
        <a class="btn" href="#/">
          Open foxsync
        </a>
      </p>
    </Banner>
  );
  return (
    <div class="main" data-testid="connect-to" data-state={v.state}>
      <PageHead title={v.install ? "Install foxsync" : "Connect this computer"} />
      {v.state === "bad" && stop("This link is not a foxsync link", "Nothing was changed.")}
      {v.state === "same" && stop("This computer is connected already", "It is connected to " + v.host + ".")}
      {v.state === "other" && stop("This computer is connected to another server", "It is connected to " + v.current + ". The link was for " + v.host + ". Nothing was changed.")}
      {v.state === "policy" && stop("Your administrator set another server", "Your administrator set the server of this computer to " + v.current + ". The link was for " + v.host + ". Nothing was changed.")}
      {v.state === "ask" && (
        <div class="card pad stack">
          {v.admin && v.host ? (
            <label class="field">
              Connect this computer to
              <input class="input mono" type="text" data-testid="connect-fixed" value={v.host} disabled />
              <span class="small muted">Set by your administrator</span>
            </label>
          ) : v.host ? (
            <>
              <p data-testid="connect-asks">{server ? "A website asks to connect this computer to" : "Connect this computer to"}</p>
              <p class="mono" data-testid="connect-host" style="font-size:1.6rem;overflow-wrap:anywhere">
                <HostName host={v.host} domain={v.domain} />
              </p>
              {v.punycode && (
                <Banner level="bad" title="This address uses letters of another alphabet">
                  It can look like an address you know and be another one. Cancel unless your administrator gave you exactly this.
                </Banner>
              )}
              <p>Only go on if you started this yourself on that website, or your administrator gave you this address.</p>
            </>
          ) : (
            <label class="field">
              Address of your foxsync server
              <input class="input mono" type="text" data-testid="connect-address" placeholder="sync.example.org" value={typed} disabled={a.busy} onInput={(e) => setTyped((e.target as HTMLInputElement).value)} />
              <span class="small">Your administrator gave you this address.</span>
            </label>
          )}
          {v.repair && <p>{v.repair}</p>}
          {v.install && <p>foxsync is then installed for your account.</p>}
          {a.error && <ErrorBox error={a.error} what="That did not work" />}
          <ProgressLines lines={lines} />
          <p>
            <button class="btn primary big" data-testid="connect-yes" disabled={a.busy || !address} onClick={connect}>
              {a.busy && <Spinner />} Connect
            </button>{" "}
            <button class="btn" data-testid="connect-no" disabled={a.busy} onClick={cancel}>
              Cancel
            </button>
          </p>
        </div>
      )}
    </div>
  );
}
