import { useState } from "preact/hooks";
import { remote, toast, useAsync } from "../store";
import type { UpdateTargetState } from "../types";
import { Banner, ConfirmDialog, ErrorBox, Loading, PageHead, Pill, RefreshBar, useAction } from "../ui";

const adm = () => remote().admin;

/** Admin: which version of foxsync the computers run (DESIGN section 49). */
export function UpdateControl() {
  const st = useAsync<UpdateTargetState>(() => adm().updateTarget(), []);
  const a = useAction();
  const [pick, setPick] = useState("");
  const [rollbackTo, setRollbackTo] = useState<string | null>(null);
  const d = st.data;

  const set = async (version: string | null) => {
    const r = await a.run(async () => (await adm().setUpdateTarget(version), true));
    if (r) {
      toast(version ? `Computers will follow ${version}.` : "Computers follow the newest release again.");
      st.reload();
    }
  };

  return (
    <>
      <PageHead title="Updates" sub="Which version of foxsync the computers run. They follow this on their next request." />
      <RefreshBar onRefresh={st.reload} loading={st.loading} updatedAt={st.updatedAt} />
      {st.loading && !d && <Loading />}
      {st.error && <ErrorBox error={st.error} retry={st.reload} what="Could not load the update settings" />}
      {d && (
        <>
          <section class="block" aria-label="Target version">
            <header>
              <h3>Target version</h3>
            </header>
            <div class="card pad stack" data-testid="update-target">
              <div class="row">
                <span class="mono" data-testid="target-version">{d.target.version ?? "nothing published"}</span>{" "}
                {d.target.source === "default" ? <Pill level="neutral">default: the newest plain release</Pill> : <Pill level="info">set by an administrator</Pill>}{" "}
                {d.target.rollback && <Pill level="warn">roll back</Pill>}
              </div>
              {d.target.stale && <Banner level="warn" title="The version that was set is no longer on the server">The default applies instead.</Banner>}
              <p class="muted small">
                A computer installs exactly this version: never a newer build it finds itself. A lower target does not downgrade anything by itself; use Roll back for that. Computers that have
                automatic updates switched off show it and wait for the person at the computer.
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
                  Use this version
                </button>
                <button class="btn" disabled={!pick || a.busy} onClick={() => setRollbackTo(pick)} data-testid="target-rollback">
                  Roll back to it…
                </button>
                <button class="btn" disabled={a.busy || d.target.source === "default"} onClick={() => set(null)} data-testid="target-default">
                  Back to the default
                </button>
              </div>
              {a.error && <ErrorBox error={a.error} what="Could not change the target" />}
            </div>
          </section>

          <section class="block" aria-label="Published versions">
            <header>
              <h3>Published versions</h3>
            </header>
            <div class="card pad">
              <table class="table" data-testid="published-versions">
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
                      <td class="mono">{v.version}</td>
                      <td>{v.plain ? "release" : "test build"}</td>
                      <td class="mono">{v.min_version ?? <span class="muted">none</span>}</td>
                      <td>{v.published_at ? v.published_at.slice(0, 10) : <span class="muted">unknown</span>}</td>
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
            toast(`Computers will roll back to ${rollbackTo}, where their floor allows it.`);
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
