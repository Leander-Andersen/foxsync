import { useState } from "preact/hooks";
import { remote, toast, useAsync } from "../store";
import type { UpdateTargetState } from "../adminapi/devices";
import type { UpdateChannel } from "../types";
import { Banner, ConfirmDialog, ErrorBox, Loading, PageHead, Pill, RefreshBar, useAction } from "../ui";

const adm = () => remote().admin;

/** Admin: which version of foxsync the computers run (DESIGN section 49). */
export function UpdateControl() {
  const st = useAsync<UpdateTargetState>(() => adm().updateTarget(), []);
  const a = useAction();
  const [pick, setPick] = useState("");
  const [rollbackTo, setRollbackTo] = useState<string | null>(null);
  const [chan, setChan] = useState<UpdateChannel | null>(null);
  const d = st.data;

  const set = async (version: string | null) => {
    const r = await a.run(async () => (await adm().setUpdateTarget(version), true));
    if (r) {
      toast(version ? `Every computer is locked to ${version}.` : "The lock is removed. Computers follow their channel again.");
      st.reload();
    }
  };

  const saveMin = async (v: string) => {
    const r = await a.run(async () => (await adm().setMinMainVersion(v === "" ? null : v), true));
    if (r) {
      toast(v === "" ? "Main: computers must run the version one release behind the newest to sync changes." : `Main: computers must run ${v} or newer to sync changes.`);
      st.reload();
    }
  };

  const saveChannel = async (c: UpdateChannel) => {
    const r = await a.run(async () => (await adm().setServerChannel(c), true));
    if (r) {
      toast(`Every computer now follows the ${c} channel (except accounts with their own setting).`);
      setChan(null);
      st.reload();
    }
  };

  return (
    <>
      <PageHead title="Updates" sub="Computers follow the server's channel (main or beta) unless you lock them to one version. They pick up a change on their next request." />
      <RefreshBar onRefresh={st.reload} loading={st.loading} updatedAt={st.updatedAt} />
      {st.loading && !d && <Loading />}
      {st.error && <ErrorBox error={st.error} retry={st.reload} what="Could not load the update settings" />}
      {d && (
        <>
          <section class="block" aria-label="Server channel">
            <header>
              <h3>Server channel</h3>
              <span class="sub">The channel every computer follows</span>
            </header>
            <div class="card pad stack" data-testid="server-channel-card">
              <div>
                Following: <strong data-testid="server-channel">{d.server_channel}</strong>{" "}
                <span class="muted small">{d.server_channel === "beta" ? "the newest release or test build" : "the newest release"}</span>
              </div>
              <div class="row">
                <select
                  class="input"
                  style="max-width:24em"
                  value={chan ?? d.server_channel}
                  onChange={(e) => setChan((e.target as HTMLSelectElement).value as UpdateChannel)}
                  aria-label="Channel every computer follows"
                  data-testid="server-channel-pick"
                >
                  <option value="main">Main: the newest release</option>
                  <option value="beta">Beta: the newest release or test build</option>
                </select>
                <button class="btn primary" disabled={a.busy || chan === null || chan === d.server_channel} onClick={() => chan && saveChannel(chan)} data-testid="server-channel-save">
                  Save channel
                </button>
              </div>
              <p class="muted small">
                Computers do not choose a channel. To try a build on one account only, set a channel for that account under Admin, Accounts. Switching from beta to main never downgrades a computer:
                it stays on its build until main passes it.
              </p>
            </div>
          </section>

          {d.commit_floor && <MinimumToSync f={d.commit_floor} busy={a.busy} onPick={saveMin} />}

          <section class="block" aria-label="Target version">
            <header>
              <h3>Channels and lock</h3>
            </header>
            <div class="card pad stack" data-testid="update-target">
              <div class="stack" data-testid="channels">
                <div>
                  Main: <span class="mono" data-testid="channel-main">{d.channels.main ?? "nothing published"}</span> <span class="muted small">the newest release</span>
                </div>
                <div>
                  Beta: <span class="mono" data-testid="channel-beta">{d.channels.beta ?? "nothing published"}</span> <span class="muted small">the newest release or test build, never behind main</span>
                </div>
                <div>
                  Lock:{" "}
                  <span class="mono" data-testid="target-version">{d.stored && d.target.source === "set" ? d.target.version : "none"}</span>{" "}
                  {d.target.source === "set" ? <Pill level="info">every computer is locked</Pill> : <Pill level="neutral">computers follow their channel</Pill>}{" "}
                  {d.target.rollback && <Pill level="warn">roll back</Pill>}
                </div>
              </div>
              {d.target.stale && <Banner level="warn" title="The version that was locked is no longer on the server">The channels apply instead.</Banner>}
              <p class="muted small">
                Each computer follows the server channel above, or the channel an administrator set for its account. A lock overrides every channel. A computer installs exactly its target: never a newer
                build it finds itself. A lower target does not downgrade anything by itself; use Roll back for that. Computers that have automatic updates switched off show it and wait for the person
                at the computer.
              </p>
              <div class="row">
                <select class="input" style="max-width:18em" value={pick} onChange={(e) => setPick((e.target as HTMLSelectElement).value)} aria-label="Version to run" data-testid="target-pick">
                  <option value="">Choose a version…</option>
                  {d.available.map((v) => (
                    <option key={v.version} value={v.version}>
                      {v.version} {v.plain ? "(release)" : "(test build)"}
                    </option>
                  ))}
                </select>
                <button class="btn primary" disabled={!pick || a.busy} onClick={() => set(pick)} data-testid="target-set">
                  Lock every computer to this version
                </button>
                <button class="btn" disabled={!pick || a.busy} onClick={() => setRollbackTo(pick)} data-testid="target-rollback">
                  Lock and roll back to it…
                </button>
                <button class="btn" disabled={a.busy || !d.stored} onClick={() => set(null)} data-testid="target-default">
                  Remove the lock
                </button>
              </div>
              {a.error && <ErrorBox error={a.error} what="Could not change the target" />}
            </div>
          </section>

          <section class="block" aria-label="Published versions">
            <header>
              <h3>Published versions</h3>
            </header>
            <div class="card pad scroll-x">
              <table class="t stackable" aria-label="Published versions" data-testid="published-versions">
                <thead>
                  <tr>
                    <th>Version</th>
                    <th>Kind</th>
                    <th>Oldest version it allows rolling back to</th>
                    <th>Published</th>
                  </tr>
                </thead>
                <tbody>
                  {d.available.map((v) => (
                    <tr key={v.version}>
                      <td class="mono" data-label="Version">{v.version}</td>
                      <td data-label="Kind">{v.plain ? "release" : "test build"}</td>
                      <td class="mono" data-label="Oldest rollback">{v.min_version ?? <span class="muted">none</span>}</td>
                      <td data-label="Published">{v.published_at ? v.published_at.slice(0, 10) : <span class="muted">unknown</span>}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
              <p class="muted small">
                Each release carries a floor. A computer remembers the highest floor it has seen and never installs anything older, even when you ask for a roll back.
              </p>
            </div>
          </section>

          <section class="block" aria-label="Computers by version">
            <header>
              <h3>Computers by version</h3>
            </header>
            <div class="card pad" data-testid="by-version">
              {d.devices_by_version.length === 0 && <span class="muted">No computers yet.</span>}
              {d.devices_by_version.map((c) => (
                <div key={c.version ?? "?"}>
                  <span class="mono">{c.version ?? "unknown (older than 0.11)"}</span>: {c.count}
                  {c.version && d.target.version && c.version !== d.target.version ? <span class="muted small"> (not on the target yet)</span> : null}
                </div>
              ))}
            </div>
          </section>
        </>
      )}
      {rollbackTo && (
        <ConfirmDialog
          title={`Roll back to ${rollbackTo}?`}
          confirmLabel="Roll back"
          danger
          onClose={() => setRollbackTo(null)}
          onConfirm={async () => {
            await adm().setUpdateTarget(rollbackTo, true);
            toast(`Every computer is locked to ${rollbackTo} and rolls back to it, where its floor allows it.`);
            st.reload();
          }}
        >
          <p>
            Computers that run a newer version install {rollbackTo} on their next request. A computer never goes below the floor it has seen, so some may refuse. Computers older than 0.11
            ignore a roll back.
          </p>
        </ConfirmDialog>
      )}
    </>
  );
}

/** The oldest version whose computers may upload changes (DESIGN section 58). Self-contained: only reads `commit_floor`. */
function MinimumToSync({ f, busy, onPick }: { f: NonNullable<UpdateTargetState["commit_floor"]>; busy: boolean; onPick: (v: string) => void }) {
  const at = f.main_default ? f.main_options.indexOf(f.main_default) : -1;
  const older = at >= 0 ? f.main_options.slice(at + 1) : [];
  const chosen = f.main_chosen ?? "";
  return (
    <section class="block" aria-label="Minimum version for syncing">
      <header>
        <h3>Minimum version for syncing</h3>
        <span class="sub">A computer below it can still download changes but cannot upload until it updates</span>
      </header>
      <div class="card pad stack" data-testid="commit-floor">
        <div class="stack">
          <label for="min-main">Main channel</label>
          <select
            id="min-main"
            class="input"
            style="max-width:26em"
            value={chosen}
            disabled={busy || !f.main_default}
            onChange={(e) => onPick((e.target as HTMLSelectElement).value)}
            data-testid="min-main-pick"
          >
            <option value="">One release behind newest ({f.main_default ?? "nothing published"})</option>
            {older.map((v) => (
              <option key={v} value={v}>
                {v}
              </option>
            ))}
          </select>
          {chosen !== "" && (
            <Banner level="warn" title="Older versions are allowed">
              Older versions may have known issues and can cause problems when they sync with newer computers. Use at your own risk.
            </Banner>
          )}
        </div>
        <p data-testid="min-beta">Beta: computers must run the newest beta ({f.beta ?? "nothing published"}) to sync changes.</p>
        <p class="muted small">A version lock lowers the minimum to the locked version.</p>
      </div>
    </section>
  );
}
