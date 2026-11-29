import { useEffect } from "preact/hooks";
import type { LocalBackend } from "./backend";
import { liveDevices, problems } from "./derive";
import { Banner, IconAlert, IconDevices, IconFolder, IconFox, IconGear, IconHome, Loading, Toasts } from "./ui";
import { backend, isLocal, local, startPolling, useAsync, useOverview, useRoute } from "./store";
import type { LocalStatus, UiConfig } from "./types";
import { Conflicts } from "./views/Conflicts";
import { Devices } from "./views/Devices";
import { Enroll } from "./views/Enroll";
import { LocalProfiles } from "./views/LocalProfiles";
import { Overview } from "./views/Overview";
import { Profile } from "./views/Profile";
import { Settings } from "./views/Settings";

export function App({ config }: { config: UiConfig }) {
  useEffect(() => {
    if (config.mode === "remote") startPolling();
  }, []);
  if (config.mode === "local") return <LocalGate config={config} />;
  return <Shell config={config} status={null} />;
}

/** Local mode: the device must be enrolled and hold the master key before anything else works. */
function LocalGate({ config }: { config: UiConfig }) {
  const st = useAsync(() => local().status(), []);
  useEffect(() => {
    if (st.data?.enrolled && st.data.unlocked) startPolling();
  }, [st.data?.enrolled, st.data?.unlocked]);
  if (st.loading && !st.data) return <Loading what="Connecting to foxsync on this computer…" />;
  if (st.error)
    return (
      <div class="main">
        <Banner level="bad" title="Cannot talk to foxsync">
          {st.error.message} If you opened this page from an old tab, run <code>foxsync ui</code> again and use the new address.
        </Banner>
      </div>
    );
  const s = st.data!;
  if (!s.enrolled)
    return (
      <div class="main">
        <h1>This device is not enrolled yet</h1>
        <p class="muted">Enroll first, then come back to this page. In a terminal:</p>
        <pre class="logbox">foxsync enroll --server https://your-foxsync-server</pre>
      </div>
    );
  if (!s.unlocked)
    return (
      <div class="main">
        <h1>This device has no encryption key yet</h1>
        <p>Profile content is end-to-end encrypted, so this page cannot show anything until the device has the key. Either:</p>
        <ul>
          <li>on a device that is already unlocked, run <code>foxsync ui</code>, open Devices and choose "Share key" for this device, or</li>
          <li>run <code>foxsync unlock --recovery-key -</code> here and paste your recovery key.</li>
        </ul>
        <button class="btn" onClick={st.reload}>Check again</button>
      </div>
    );
  return <Shell config={config} status={s} />;
}

function Shell({ config, status }: { config: UiConfig; status: LocalStatus | null }) {
  const route = useRoute();
  const ov = useOverview();
  const probs = ov.data ? problems(ov.data) : [];
  const conflictCount = ov.data ? liveDevices(ov.data).reduce((n, d) => n + d.variants.reduce((m, v) => m + (v.conflicts > 0 ? 1 : 0), 0), 0) : 0;
  const devBadge = ov.data ? ov.data.enrollments.length + liveDevices(ov.data).filter((d) => !d.has_wrapped_key).length : 0;
  const cur = route.parts[0] ?? "";
  const NavLink = (p: { href: string; id: string; label: string; icon: any; badge?: number }) => (
    <a href={p.href} aria-current={cur === p.id ? "page" : undefined}>
      <p.icon />
      <span>{p.label}</span>
      {!!p.badge && <span class="badge" aria-label={`${p.badge} need attention`}>{p.badge}</span>}
    </a>
  );
  let view;
  switch (cur) {
    case "":
      view = <Overview problems={probs} />;
      break;
    case "profile":
      view = <Profile id={route.parts[1] ?? ""} />;
      break;
    case "conflicts":
      view = <Conflicts />;
      break;
    case "local":
      view = isLocal() ? <LocalProfiles /> : <NotHere />;
      break;
    case "devices":
      view = <Devices />;
      break;
    case "enroll":
      view = <Enroll code={route.query.get("code") ?? ""} />;
      break;
    case "settings":
      view = <Settings status={status} />;
      break;
    default:
      view = <NotHere />;
  }
  return (
    <div class="shell">
      <aside class="side">
        <a class="brand" href="#/">
          <IconFox /> foxsync
        </a>
        <nav class="nav" aria-label="Main">
          <NavLink href="#/" id="" label="Overview" icon={IconHome} badge={probs.filter((p) => p.level === "bad").length} />
          <NavLink href="#/conflicts" id="conflicts" label="Conflicts" icon={IconAlert} badge={conflictCount} />
          {backend.mode === "local" && <NavLink href="#/local" id="local" label="This computer" icon={IconFolder} />}
          <NavLink href="#/devices" id="devices" label="Devices" icon={IconDevices} badge={devBadge} />
          <NavLink href="#/settings" id="settings" label="Settings" icon={IconGear} />
        </nav>
        <div class="foot">
          <span class="mode">{backend.mode === "local" ? "This computer" : "Web"}</span>
          <div style="margin-top:6px">v{config.version ?? "dev"}</div>
        </div>
      </aside>
      <div>
        <div class="topbar">
          <IconFox /> foxsync <span class="mode right">{backend.mode === "local" ? "This computer" : "Web"}</span>
        </div>
        <main class="main" id="main">
          {ov.error && !ov.data && <Banner level="bad" title="Could not load the overview">{ov.error.message}</Banner>}
          {ov.error && ov.data && (
            <div style="margin-bottom:12px">
              <Banner level="warn" title="Showing the last data we had">
                The latest refresh failed: {ov.error.message}
              </Banner>
            </div>
          )}
          {ov.loading && !ov.data ? <Loading what="Loading profiles and devices…" /> : view}
        </main>
      </div>
      <Toasts />
    </div>
  );
}

function NotHere() {
  return (
    <div class="empty card">
      <h3>Nothing here</h3>
      <p>
        That page does not exist{isLocal() ? "" : ", or it is only available in the local app (run foxsync ui on one of your computers)"}. <a href="#/">Back to the overview</a>.
      </p>
    </div>
  );
}

export type { LocalBackend };
