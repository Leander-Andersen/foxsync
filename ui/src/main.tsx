import { render } from "preact";
import { App } from "./app";
import { adoptToken, loadConfig, makeLocal, makeRemote } from "./backend";
import { setBackend } from "./store";
import "./styles.css";

async function boot() {
  const root = document.getElementById("app")!;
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

/** The local server exits after an update (or when idle): say so instead of leaving a page that fails on every click. */
function watchServer(loaded: string | null | undefined) {
  let misses = 0;
  const note = (text: string) => {
    let el = document.getElementById("server-gone");
    if (!el) {
      el = document.createElement("div");
      el.id = "server-gone";
      el.setAttribute("role", "alert");
      el.setAttribute("style", "position:fixed;left:0;right:0;top:0;z-index:99;padding:10px 16px;background:#7a4b00;color:#fff;text-align:center;font:600 14px system-ui");
      document.body.appendChild(el);
    }
    el.textContent = text;
  };
  // PF-12: a hidden tab does not poll; it checks once when it becomes visible again.
  const check = async () => {
    try {
      const r = await fetch("ui-config.json", { cache: "no-store" });
      const c = (await r.json()) as { version?: string };
      misses = 0;
      if (loaded && c.version && c.version !== loaded) {
        note("foxsync was updated — reloading");
        setTimeout(() => location.reload(), 800);
      }
    } catch {
      if (++misses >= 2) note("foxsync was updated or stopped. Open it again from the tray menu or with: foxsync gui");
    }
  };
  setInterval(() => {
    if (document.visibilityState === "visible") void check();
  }, 8000);
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") void check();
  });
}
void boot();
