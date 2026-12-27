import { render } from "preact";
import { App } from "./app";
import { adoptToken, keepAlive, loadConfig, makeLocal, makeRemote } from "./backend";
import { setBackend } from "./store";
import { farewell } from "./views/Uninstall";
import "@fontsource/ibm-plex-sans/latin-400.css";
import "@fontsource/ibm-plex-sans/latin-500.css";
import "@fontsource/ibm-plex-sans/latin-600.css";
import "@fontsource/ibm-plex-mono/latin-400.css";
import "./styles.css";
// one file per area, after the base file and always in this order
import "./styles/overview.css";
import "./styles/daily.css";
import "./styles/admin.css";
import "./styles/backup.css";
import "./styles/devices.css";
import "./styles/invites.css";
import "./styles/mail.css";

async function boot() {
  const root = document.getElementById("app")!;
  // a one-time link pasted into a tab that already shows foxsync only changes the fragment: the browser loads nothing
  addEventListener("hashchange", () => {
    if (/[#&]c=[0-9a-f]{32}/.test(location.hash)) location.reload();
  });
  await adoptToken();
  let cfg;
  try {
    cfg = await loadConfig();
  } catch (e) {
    root.textContent = "foxsync could not load its configuration: " + (e as Error).message;
    return;
  }
  setBackend(cfg.mode === "local" ? makeLocal() : makeRemote());
  render(<App config={cfg} />, root);
  if (cfg.mode === "local") watchServer(cfg.version);
}

/**
 * The local server restarts itself after an update (same port, same session), so the page reconnects by itself and
 * reloads once it sees the new version. It exits only when it is stopped or was idle for an hour: a tab that is still
 * open prevents the second with a keepalive, since a hidden tab does not poll.
 */
const KEEPALIVE_MS = 10 * 60 * 1000;

function watchServer(loaded: string | null | undefined) {
  let misses = 0;
  const note = (text: string) => {
    let el = document.getElementById("server-gone");
    if (!el) {
      el = document.createElement("div");
      el.id = "server-gone";
      el.setAttribute("role", "alert");
      el.style.cssText = "position:fixed;left:0;right:0;top:0;z-index:99;padding:10px 16px;background:#7a4b00;color:#fff;text-align:center;font:600 14px system-ui"; // a style attribute is refused by the page\'s own content security policy
      document.body.appendChild(el);
    }
    el.textContent = text;
  };
  // PF-12: a hidden tab does not poll; it checks once when it becomes visible again.
  const check = async () => {
    if (farewell.said) return;
    try {
      const r = await fetch("ui-config.json", { cache: "no-store" });
      const c = (await r.json()) as { version?: string };
      misses = 0;
      if (loaded && c.version && c.version !== loaded) {
        note("foxsync was updated — reloading");
        setTimeout(() => location.reload(), 800);
      }
    } catch {
      // an update takes the server away for a second or two; only a longer gap is worth a message
      if (++misses >= 4) note("foxsync was updated or stopped. Open it again from the application menu (Start menu on Windows) or the tray icon (command: foxsync gui)");
    }
  };
  setInterval(() => {
    if (document.visibilityState === "visible") void check();
  }, 8000);
  // PF-12 keepalive: visible or hidden, tell the server now and then that this tab is still here
  setInterval(() => void keepAlive(), KEEPALIVE_MS);
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") void check();
  });
}
void boot();
