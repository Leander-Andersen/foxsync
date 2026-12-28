import { installerUrl, useInstallers, type InstallerKey } from "../../installers";
import { Banner, CommandBox, Loading, PageHead } from "../../ui";

const POLICY_KEY = "HKLM\\Software\\Policies\\foxsync";

const mb = (n: number) => `${(n / 1e6).toFixed(1)} MB`;

/** What an administrator needs to roll foxsync out (DESIGN section 102.3, 102.4). Also: `foxsync admin installers`. */
export function Installers() {
  const q = useInstallers();
  const head = <PageHead title="Installers" sub="Files to put foxsync on many computers at once." />;
  if (q.loading && q.data === undefined)
    return (
      <>
        {head}
        <Loading />
      </>
    );
  const i = q.data;
  if (!i)
    return (
      <>
        {head}
        <Banner level="info" title="This server has no installers yet">
          They come with a release that was built with them. Until then, people install with the command on their Computers page.
        </Banner>
      </>
    );
  const origin = location.origin;
  const msi = i.files["windows.msi"];
  const debs = (["linux-amd64.deb", "linux-arm64.deb", "linux-armhf.deb"] as InstallerKey[]).filter((k) => i.files[k]);
  const file = (k: InstallerKey) => {
    const f = i.files[k]!;
    return (
      <a href={installerUrl(k)} class="wrapany">
        {f.name} <span class="muted small">({mb(f.size)})</span>
      </a>
    );
  };
  return (
    <>
      {head}
      <p>
        Version <strong class="mono">{i.version}</strong>. Each file only puts a starter on the computer: every person's own foxsync is installed from this server when they first open it, and updates itself.
      </p>

      {msi && (
        <section class="block" aria-label="Windows" data-testid="installers-windows">
          <header>
            <h2>Windows</h2>
          </header>
          <div class="card pad stack">
            <p data-testid="which-file">
              <strong>Installing with Intune or any other management tool? Use the MSI.</strong> The .exe is for one person who opens it themselves: started by such a tool it would install for the wrong user.
            </p>
            <p>{file("windows.msi")}</p>
            <p>Install for everybody on a computer, without questions (as administrator):</p>
            <CommandBox cmd={`msiexec /i ${msi.name} /qn SERVER=${origin}`} what="install command" />
            <p>Remove it again:</p>
            <CommandBox cmd={`msiexec /x ${msi.name} /qn`} what="removal command" />
            <Banner level="warn" title="Removing the MSI leaves people's own copies">
              It removes the starter only. Each person's foxsync stays and goes on syncing. To end that too, remove their computers here, and run <code>"%LOCALAPPDATA%\foxsync\foxsync.exe" uninstall --yes</code> as that person.
            </Banner>
            <h3>Intune and other management tools</h3>
            <p>
              Upload the MSI and give the same <code>SERVER=</code> argument as above.
            </p>
            <p>
              <strong>Intune</strong> <span class="muted">(not yet tested by us)</span>: line-of-business app, device context, command-line arguments <code>SERVER={origin}</code>, “Ignore app version” set to Yes.
              {msi.product_code && (
                <>
                  {" "}
                  Product code: <code class="wrapany">{msi.product_code}</code>
                </>
              )}
            </p>
            <p>
              <strong>Policy</strong> (Group Policy or your own tool): the text value <code>ServerUrl</code> in <code class="wrapany">{POLICY_KEY}</code>. People cannot change an address set there.
            </p>
            <CommandBox cmd={`reg add ${POLICY_KEY} /v ServerUrl /t REG_SZ /d ${origin} /f`} what="policy command" />
          </div>
        </section>
      )}

      {debs.length > 0 && (
        <section class="block" aria-label="Linux" data-testid="installers-linux">
          <header>
            <h2>Debian and Ubuntu</h2>
          </header>
          <div class="card pad stack">
            {debs.map((k) => (
              <p key={k}>{file(k)}</p>
            ))}
            <p>Install, and set the server's address for everybody (people cannot change an address set there):</p>
            <CommandBox cmd={`sudo apt install ./foxsync_${i.version}_amd64.deb`} what="install command" />
            <CommandBox cmd={`sudo mkdir -p /etc/foxsync && echo ${origin} | sudo tee /etc/foxsync/server`} what="address command" />
          </div>
        </section>
      )}

      <section class="block" aria-label="What every person still does">
        <header>
          <h2>What every person still does</h2>
        </header>
        <div class="card pad">
          <ol class="how">
            <li>Open foxsync from the Start menu or application menu (nothing starts by itself).</li>
            <li>Sign in on this website and connect the computer.</li>
            <li>Save the recovery key, or get the key from another computer of their own.</li>
            <li>Choose what to sync.</li>
          </ol>
        </div>
      </section>

      <section class="block" aria-label="Limits">
        <header>
          <h2>Where it may not run</h2>
        </header>
        <div class="card pad stack">
          <p>
            <strong>AppLocker</strong> with its usual rules blocks programs in a person's own folder, where foxsync runs. foxsync is not code-signed, so only a hash rule for every version allows it.
          </p>
          <p>
            <strong>Smart App Control</strong> does not start programs it does not know, and offers no “Run anyway”. It is usually off on computers a company manages.
          </p>
        </div>
      </section>

      <section class="block" aria-label="Check the files">
        <header>
          <h2>Check that a file is ours</h2>
        </header>
        <div class="card pad stack">
          <p>
            Download the signed list and its signature, and take the public key from the program's source code (<code class="wrapany">agent/internal/release/pubkey.pem</code>), not from this server. Then compare the file's SHA-256 with the list.
          </p>
          <CommandBox cmd={`curl -fsSO ${origin}/agent/${i.version}/installers.json -O ${origin}/agent/${i.version}/installers.json.sig`} what="download command" />
          <CommandBox cmd={"openssl base64 -d -A -in installers.json.sig -out sig.bin && openssl pkeyutl -verify -rawin -pubin -inkey pubkey.pem -sigfile sig.bin -in installers.json"} what="check command" />
          <details>
            <summary>SHA-256 of each file here</summary>
            <ul class="small">
              {Object.entries(i.files).map(([k, f]) => (
                <li key={k} class="wrapany">
                  {f.name}: <code class="wrapany">{f.sha256}</code>
                </li>
              ))}
            </ul>
          </details>
        </div>
      </section>
    </>
  );
}
