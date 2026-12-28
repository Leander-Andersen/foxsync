import { useState } from "preact/hooks";
import { connectLink, installerUrl, useInstallers, type Installers } from "../installers";
import { CommandBox, Loading } from "../ui";

export type InstallOS = "linux" | "windows";

/** The system the browser runs on, to start on (the page is often opened on the new computer). */
export function guessOS(ua: string = typeof navigator === "undefined" ? "" : navigator.userAgent): InstallOS {
  return /Windows/i.test(ua) ? "windows" : "linux";
}

/**
 * How foxsync gets onto a computer (DESIGN sections 102.6, 120): a file to download and a button that connects. Windows
 * has the installer only; Linux also has the terminal command behind a closed line.
 */
export function InstallCommands({ origin }: { origin: string }) {
  const q = useInstallers();
  if (q.loading && q.data === undefined) return <Loading />;
  const i = q.data;
  if (!i || !(i.files["windows.msi"] || i.files["linux-amd64.deb"]))
    return (
      <div class="install" data-testid="install">
        <Terminal origin={origin} />
      </div>
    );
  return (
    <div class="install" data-testid="install">
      <Download i={i} origin={origin} />
    </div>
  );
}

function Download({ i, origin }: { i: Installers; origin: string }) {
  const can = { windows: !!i.files["windows.msi"], linux: !!i.files["linux-amd64.deb"] };
  const guess = guessOS();
  const [os, setOS] = useState<InstallOS>(can[guess] ? guess : can.windows ? "windows" : "linux");
  const other: InstallOS = os === "windows" ? "linux" : "windows";
  const link = connectLink(new URL(origin).host);
  return (
    <div data-testid="download" data-os={os}>
      <p class="row">
        <a class="btn primary big" data-testid="download-main" href={installerUrl(os === "windows" ? "windows.msi" : "linux-amd64.deb")}>
          {os === "windows" ? "Download foxsync for Windows" : "Download foxsync for Linux"}
        </a>
        {can[other] && (
          <button class="btn" data-testid="download-other" onClick={() => setOS(other)}>
            For {other === "windows" ? "Windows" : "Linux"} instead
          </button>
        )}
      </p>
      {os === "windows" ? (
        <p class="small" data-testid="publisher">
          Open the file; it installs foxsync for your own account. This is a test version and is not code-signed, so Windows may show “Windows protected your PC” or name the publisher as unknown. Whether to run it is your decision: if you are not sure where it comes from, do not.
        </p>
      ) : (
        <>
          <p class="small" data-testid="publisher">
            Open the downloaded file and choose <strong>Install</strong>. Then open foxsync from your application menu.
          </p>
          {(i.files["linux-arm64.deb"] || i.files["linux-armhf.deb"]) && (
            <p class="small muted">
              ARM computer?{" "}
              {i.files["linux-arm64.deb"] && <a href={installerUrl("linux-arm64.deb")}>64-bit ARM</a>}{" "}
              {i.files["linux-armhf.deb"] && <a href={installerUrl("linux-armhf.deb")}>32-bit ARM</a>}
            </p>
          )}
        </>
      )}
      {os === "linux" && (
        <details style="margin-top:var(--s4)">
          <summary>Use a terminal instead</summary>
          <Terminal origin={origin} />
        </details>
      )}
      {link && (
        <>
          <p style="margin-top:var(--s4)">
            Installed it?{" "}
            <a class="btn" data-testid="connect-link" href={link}>
              Connect this computer
            </a>
          </p>
          <p class="small muted">Nothing happened? Open foxsync from the Start menu or application menu instead; if it is not there, download and open the file above.</p>
        </>
      )}
    </div>
  );
}

/** The command for Linux. Windows has no command: its installer is a file to open. */
function Terminal({ origin }: { origin: string }) {
  return (
    <div style="margin-top:var(--s3)">
      <ol class="how small">
        <li>Press Copy.</li>
        <li>Open the program called <strong>Terminal</strong>.</li>
        <li>Press Ctrl+Shift+V, then Enter. foxsync opens by itself.</li>
      </ol>
      <CommandBox cmd={`curl -fsSL ${origin}/install.sh | sh`} what="install command" />
      <p class="small muted">For Windows this server has an installer to download, when its release was built with one.</p>
    </div>
  );
}
