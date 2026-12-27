import { QueuePanel } from "./queuepanel";
import { useEffect, useState } from "preact/hooks";
import type { LocalBackend } from "./backend";
import { attentionCount, liveDevices, missingKeys, problems, tabTitle } from "./derive";
import { PageHead, Banner, ErrorBox, IconAlert, IconDevices, IconFolder, IconFox, IconGear, IconHome, IconMerge, IconUser, Loading, SignOut, Spinner, Toasts, useAction } from "./ui";
import { backend, isLocal, local, remote, refresh, setSession, startPolling, useAsync, useOverview, useRoute } from "./store";
import { familyName, OPEN_APP } from "./format";
import type { LocalStatus, Session, UiConfig } from "./types";
import { Account } from "./views/Account";
import { Admin } from "./views/admin/index";
import { SignupPanel, SignupScreen } from "./views/Signup";
import { Conflicts } from "./views/Conflicts";
import { SettingsCopy } from "./views/SettingsCopy";
import { KeyOffers } from "./views/KeyConfirm";
import { DeletedNotices } from "./views/Notices";
import { Devices } from "./views/Devices";
import { Device } from "./views/Device";
import { Enroll } from "./views/Enroll";
import { LocalProfileDetail, LocalProfiles } from "./views/LocalProfiles";
import { Overview } from "./views/Overview";
import { Profile } from "./views/Profile";
import { Settings } from "./views/Settings";
import { Setup } from "./views/Setup";
import { Uninstall } from "./views/Uninstall";
import { ConnectTo } from "./views/ConnectTo";

export function App({ config }: { config: UiConfig }) {
  if (config.mode === "local") return <LocalGate config={config} />;
  return <RemoteGate config={config} />;
}

/** Web mode: ask who is signed in first. No account -> sign-up; disabled -> notice; admins always get the admin section. */
function RemoteGate({ config }: { config: UiConfig }) {
  const s = useAsync(async () => {
    const x = await remote().session();
    setSession(x);
    return x;
  }, []);
  const sess: Session | null = s.data;
  const usable = !!sess?.account && !sess.account.disabled;
  useEffect(() => {
    if (usable) startPolling();
  }, [usable]);
  if (s.loading && !sess) return <Loading what="Checking who you are…" />;
  if (s.error && !sess)
    return (
      <div class="main">
        <Banner level="bad" title="Could not load your session">
          {s.error.message}
        </Banner>
        <p style="margin-top:12px">
          <button class="btn" onClick={s.reload}>
            Try again
          </button>
        </p>
      </div>
    );
  if (!sess) return null;
  if (!usable && !sess.is_admin) return <SignupScreen session={sess} reload={s.reload} />;
  return <Shell config={config} status={null} session={sess} noAccount={!usable} reloadSession={s.reload} />;
}

/** Local mode: a device that is not fully set up gets the first-run walkthrough (views/Setup.tsx). */
function LocalGate({ config }: { config: UiConfig }) {
  const route = useRoute();
  const st = useAsync(() => local().status(), []);
  // once the walkthrough has been shown it stays up until the owner leaves it, also after the status changed
  const [wizard, setWizard] = useState(false);
  const [left, setLeft] = useState(false); // the owner left the walkthrough
  useEffect(() => {
    if (st.data?.stage) setWizard(true);
  }, [st.data?.stage]);
  useEffect(() => {
    if (st.data?.enrolled && st.data.unlocked && (left || !st.data.stage)) startPolling();
  }, [st.data?.enrolled, st.data?.unlocked, st.data?.stage, left]);
  if (st.loading && !st.data) return <Loading what="Connecting to foxsync on this computer…" />;
  if (st.error)
    return (
      <div class="main">
        <Banner level="bad" title="Cannot talk to foxsync">
          {st.error.message} If you opened this page from an old tab, open foxsync again from the tray icon or the application menu and use the new window.
        </Banner>
      </div>
    );
  const s = st.data!;
  if (route.parts[0] === "connect-to") // a foxsync:// link, or a start without an own copy
    return <ConnectTo server={route.query.get("server") ?? ""} bad={route.query.has("bad")} />;
  if (route.parts[0] === "uninstall") // also for a computer that was never set up (Windows Settings > Apps opens this)
    return (
      <div class="main">
        <PageHead title="Uninstall foxsync" />
        <Uninstall />
        <p style="margin-top:var(--s5)">
          <a href="#/settings">Keep foxsync</a>
        </p>
      </div>
    );
  if (!left && (wizard || s.stage))
    return (
      <div class="main">
        <QueuePanel />
        <Setup
          onFinished={async () => {
            try {
              await local().setupFinish();
            } catch {
              /* the Shell still works without the marker */
            }
            setLeft(true);
            setWizard(false);
            st.reload();
            if (left || !s.stage) void refresh(); // connected again: do not wait for the next poll
          }}
        />
        <Toasts />
      </div>
    );
  return <Shell config={config} status={s} onAgain={() => setWizard(true)} />;
}

/** The server no longer accepts this computer (revoked): one button gets a new approval code. */
function Rejected({ onAgain }: { onAgain: () => void }) {
  const a = useAction();
  return (
    <Banner level="bad" title="This computer was removed, or was off for more than half a year">
      <p>
        The server no longer accepts it, so nothing syncs here. Connect it again and approve it like a new computer. The profiles linked here, their data and the encryption key stay.
      </p>
      {a.error && <ErrorBox error={a.error} what="Could not get an approval code" />}
      <p style="margin-top:12px">
        <button
          class="btn primary"
          data-testid="connect-again"
          disabled={a.busy}
          onClick={async () => {
            const ok = await a.run(async () => {
              await local().setupAgain();
              return true;
            });
            if (ok) onAgain();
          }}
        >
          {a.busy && <Spinner />} Connect this computer again
        </button>
      </p>
    </Banner>
  );
}

function Shell({ config, status, session, noAccount, reloadSession, onAgain }: { config: UiConfig; status: LocalStatus | null; session?: Session; noAccount?: boolean; reloadSession?: () => void; onAgain?: () => void }) {
  const route = useRoute();
  const ov = useOverview();
  // linked profiles that dropped out of the browser's profile list (this computer only): foxsync lists the ones it made
  // itself again by itself; the others are shown here with Re-register / Unlink on the profile's page
  const unreg = useAsync(async () => (isLocal() ? (await local().localProfiles()).filter((p) => p.unregistered && p.logical_id) : []), [ov.updatedAt]);
  const probs = [
    ...(ov.data ? problems(ov.data) : []),
    ...(unreg.data ?? []).map((p) => ({
      id: `u:${p.path}`,
      level: "warn" as const,
      title: `"${p.name}" is no longer in ${familyName(p.family)}'s profile list`,
      detail: `It is linked to "${p.logical_name ?? "a synced profile"}" and still syncs, but the browser does not show it. If you removed it there on purpose, unlink it; otherwise list it again with Re-register.`,
      href: `#/local/${encodeURIComponent(p.path)}`,
      action: "Fix",
    })),
  ];
  const attention = ov.data ? attentionCount(ov.data) : 0;
  useEffect(() => {
    document.title = tabTitle(attention);
  }, [attention]);
  const conflictCount = ov.data ? liveDevices(ov.data).reduce((n, d) => n + d.variants.reduce((m, v) => m + (v.conflicts > 0 ? 1 : 0), 0), 0) : 0;
  const devBadge = ov.data ? ov.data.enrollments.length + liveDevices(ov.data).filter((d) => missingKeys(ov.data!, d).length > 0).length : 0;
  const cur = route.parts[0] ?? "";
  const rejected = !!onAgain && (ov.error as { code?: string } | null)?.code === "server_rejected";
  const NavLink = (p: { href: string; id: string; label: string; icon: any; badge?: number }) => (
    <a href={p.href} aria-current={cur === p.id ? "page" : undefined}>
      <p.icon />
      <span>{p.label}</span>
      {!!p.badge && <span class="badge" aria-label={`${p.badge} need attention`}>{p.badge}</span>}
    </a>
  );
  let view;
  if (noAccount && cur !== "admin") {
    view = session && reloadSession ? <SignupPanel session={session} reload={reloadSession} /> : null;
  } else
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
      view = !isLocal() ? <NotHere /> : route.parts[1] ? <LocalProfileDetail path={dec(route.parts[1])} /> : <LocalProfiles />;
      break;
    case "settings-copy":
      view = !isLocal() ? <NotHere /> : <SettingsCopy />;
      break;
    case "devices":
      view = route.parts[1] ? <Device id={dec(route.parts[1])} /> : <Devices />;

      break;
    case "enroll":
      view = <Enroll code={route.query.get("code") ?? ""} />;
      break;
    case "account":
      view = <Account />;
      break;
    case "admin":
      view = session?.is_admin ? <Admin parts={route.parts} /> : <NotHere />;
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
       <div class="side-in">
        <a class="brand" href="#/">
          <IconFox /> foxsync
        </a>
        <nav class="nav" aria-label="Main">
          {noAccount ? (
            <NavLink href="#/" id="" label="Account" icon={IconHome} />
          ) : (
            <>
              <NavLink href="#/" id="" label="Overview" icon={IconHome} badge={probs.filter((p) => p.level === "bad").length} />
              <NavLink href="#/conflicts" id="conflicts" label="Conflicts" icon={IconAlert} badge={conflictCount} />
              {backend.mode === "local" && <NavLink href="#/local" id="local" label="This computer" icon={IconFolder} />}
              {backend.mode === "local" && <NavLink href="#/settings-copy" id="settings-copy" label="Copy settings" icon={IconMerge} />}
              <NavLink href="#/devices" id="devices" label="Devices" icon={IconDevices} badge={devBadge} />
              <NavLink href="#/account" id="account" label="Account" icon={IconUser} />
              <NavLink href="#/settings" id="settings" label="Settings" icon={IconGear} />
            </>
          )}
          {session?.is_admin && <NavLink href="#/admin" id="admin" label="Admin" icon={IconMerge} />}
        </nav>
        <div class="foot">
          <span class="mode">{backend.mode === "local" ? "This computer" : "Web"}</span>
          {session && (
            <>
              <div class="small wrapany" style="margin:6px 0 8px">{session.email}</div>
              <SignOut class="sm" />
            </>
          )}
          {config.mode === "remote" && (config.locked || config.main || config.beta) ? (
            <div style="margin-top:6px" data-testid="release-line">
              {config.locked ? (
                <>Locked to v{config.locked}</>
              ) : (
                <>
                  {config.main && <>Main v{config.main}</>}
                  {config.main && config.beta && config.beta !== config.main && " · "}
                  {config.beta && config.beta !== config.main && <>Beta v{config.beta}</>}
                </>
              )}
              {config.server_channel && (
                <div class="muted small" data-testid="server-channel-line">
                  Computers follow {config.server_channel}
                </div>
              )}
            </div>
          ) : (
            config.version && <div style="margin-top:6px">v{config.version}</div>
          )}
        </div>
       </div>
      </aside>
      <div>
        <div class="topbar">
          <IconFox /> foxsync <span class="mode right">{backend.mode === "local" ? "This computer" : "Web"}</span>
          {session && <SignOut class="sm" />}
        </div>
        <main class="main" id="main">
          {rejected && (
            <div style="margin-bottom:12px">
              <Rejected onAgain={onAgain!} />
            </div>
          )}
          {!rejected && !noAccount && ov.error && !ov.data && (
            <div style="margin-bottom:12px">
              <Banner level="bad" title="Could not load the overview">{ov.error.message}</Banner>
            </div>
          )}
          {!rejected && !noAccount && ov.error && ov.data && (
            <div style="margin-bottom:12px">
              <Banner level="warn" title="Showing the last data we had">
                The latest refresh failed: {ov.error.message}
              </Banner>
            </div>
          )}
          {isLocal() && <QueuePanel />}
          {!noAccount && isLocal() && <KeyOffers />}
          {!noAccount && isLocal() && <DeletedNotices />}
          {!noAccount && ov.loading && !ov.data && cur !== "account" ? <Loading what="Loading profiles and devices…" /> : view}
        </main>
      </div>
      <Toasts />
    </div>
  );
}

const dec = (s: string) => {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
};

function NotHere() {
  return (
    <div class="empty card">
      <h3>Nothing here</h3>
      <p>
        That page does not exist{isLocal() ? "" : ", or it is only available in the local app (" + OPEN_APP + " on one of your computers)"}. <a href="#/">Back to the overview</a>.
      </p>
    </div>
  );
}

export type { LocalBackend };
