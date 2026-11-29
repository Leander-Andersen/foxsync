import { render } from "preact";
import { App } from "./app";
import { adoptToken, loadConfig, makeLocal, makeRemote } from "./backend";
import { setBackend } from "./store";
import "./styles.css";

async function boot() {
  const root = document.getElementById("app")!;
  adoptToken();
  let cfg;
  try {
    cfg = await loadConfig();
  } catch (e) {
    root.textContent = "foxsync could not load its configuration: " + (e as Error).message;
    return;
  }
  setBackend(cfg.mode === "local" ? makeLocal() : makeRemote());
  render(<App config={cfg} />, root);
}
void boot();
