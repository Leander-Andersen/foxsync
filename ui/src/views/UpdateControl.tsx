import { LinuxOnly } from "../linuxonly";
import { useState } from "preact/hooks";
import { remote, toast, useAsync } from "../store";
import type { UpdateTargetState } from "../adminapi/devices";
import { plural } from "../format";
import { compareVersions } from "../version";
import { Banner, Dialog, ErrorBox, HoldButton, Loading, PageHead, RefreshBar, Spinner, useAction } from "../ui";

const adm = () => remote().admin;

type Choice = "main" | "beta" | "lock";
const KIND = { main: "finished versions", beta: "test versions" } as const;

/** How many computers run a version that passes `test`; `unknown` is what an unreported version counts as. */
type Row = UpdateTargetState["devices_by_version"][number];
const count = (d: UpdateTargetState, test: (v: string, c: Row) => boolean, unknown = false) => d.devices_by_version.reduce((n, c) => n + ((c.version ? test(c.version, c) : unknown) ? c.count : 0), 0);
/** what this computer is given: Windows computers may get another version than Linux ones */
const targetOf = (d: UpdateTargetState, c: Row) => (c.os === "windows" && d.windows ? d.windows.version : d.target.version);
const total = (d: UpdateTargetState) => d.devices_by_version.reduce((n, c) => n + c.count, 0);
const run = (n: number) => `${n} ${n === 1 ? "runs" : "run"}`;

/** Admin: which version of foxsync the computers run (DESIGN section 49). */
export function UpdateControl() {
  const st = useAsync<UpdateTargetState>(() => adm().updateTarget(), []);
  const [change, setChange] = useState(false);
  const d = st.data;
  return (
    <>
      <PageHead title="Updates" sub="Which version of foxsync the computers use. Normally you change nothing here: new versions install by themselves." />
      <RefreshBar onRefresh={st.reload} loading={st.loading} updatedAt={st.updatedAt} />
      {st.loading && !d && <Loading />}
      {st.error && <ErrorBox error={st.error} retry={st.reload} what="Could not load the update settings" />}
      {d && (
        <div class="updates stack">
          <Everybody d={d} onChange={() => setChange(true)} />
          {d.commit_floor && <MinimumToSync d={d} f={d.commit_floor} reload={st.reload} />}
          <details class="card tile">
            <summary>
              <span>All versions</span> <span class="muted">{d.available.length} published</span>
            </summary>
            <div class="scroll-x">
              <table class="t stackable" aria-label="Published versions" data-testid="published-versions">
                <thead>
                  <tr>
                    <th>Version</th>
                    <th>Kind</th>
                    <th>Oldest version you can go back to</th>
                    <th>Published</th>
                  </tr>
                </thead>
                <tbody>
                  {d.available.map((v) => (
                    <tr key={v.version}>
                      <td class="mono" data-label="Version">
                        {v.version}
                      </td>
                      <td data-label="Kind">
                        {v.plain ? "finished" : "test"}
                        {v.windows === false && ", Linux only"}
                      </td>
                      <td class="mono" data-label="Oldest to go back to">
                        {v.min_version ?? <span class="muted">none</span>}
                      </td>
                      <td data-label="Published">{v.published_at ? v.published_at.slice(0, 10) : <span class="muted">unknown</span>}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <p class="muted small">A computer remembers the oldest version it can go back to and never installs anything older, even when you ask it to go back.</p>
          </details>
          <ByVersion d={d} />
        </div>
      )}
      {change && d && <ChangeDialog d={d} onClose={() => setChange(false)} onDone={st.reload} />}
    </>
  );
}

/** What everybody gets, in one tile. */
function Everybody({ d, onChange }: { d: UpdateTargetState; onChange: () => void }) {
  const locked = d.target.source === "set";
  const now = d.target.version;
  const have = now ? count(d, (v, c) => v === targetOf(d, c)) : 0;
  const n = total(d);
  const own = n - (d.devices_following ?? n);
  return (
    <section class="card pad stack" aria-label="What everybody gets" data-testid="server-channel-card">
      <p class="bigline">
        Everybody gets:{" "}
        {locked ? (
          <>
            <strong data-testid="server-channel">only one version</strong>,{" "}
            <span class="mono" data-testid="target-version">
              {now}
            </span>
            {d.target.rollback && " (newer computers go back to it)"}.
          </>
        ) : (
          <>
            <strong data-testid="server-channel">{KIND[d.server_channel]}</strong> (now <span class="mono">{now ?? "nothing published"}</span>).
          </>
        )}{" "}
        {now && <span data-testid="have-it">{`${have} of ${plural(n, "computer")} ${have === 1 ? "has" : "have"} it.`}</span>}
      </p>
      {!locked && own > 0 && <p class="muted small">{`${plural(own, "computer")} follow${own === 1 ? "s" : ""} a setting of the account instead (set on the person's page).`}</p>}
      {d.windows && d.windows.version !== now && (
        <Banner level={d.windows.lock_without_windows ? "warn" : "info"} title={`Windows computers stay on ${d.windows.version ?? "what they have"}`}>
          <span data-testid="windows-stays">{now} has no Windows programs: it is for Linux only.</span>
        </Banner>
      )}
      {d.target.stale && <Banner level="warn" title="The version that everybody was to stay on is no longer on the server">Computers get {KIND[d.server_channel]} instead.</Banner>}
      <div>
        <button class="btn primary" onClick={onChange} data-testid="update-change">
          Change…
        </button>
      </div>
    </section>
  );
}

/** The three choices. Choosing one acts on nothing: what it does stands under it, with the button that does it. */
function ChangeDialog({ d, onClose, onDone }: { d: UpdateTargetState; onClose: () => void; onDone: () => void }) {
  const locked = d.target.source === "set" ? d.target.version : null;
  const current: Choice = locked ? "lock" : d.server_channel;
  const [choice, setChoice] = useState<Choice>(current);
  const [pick, setPick] = useState(locked ?? "");
  const [back, setBack] = useState(d.target.rollback);
  const [round, setRound] = useState(0);
  const a = useAction();
  const n = total(d);
  const following = d.devices_following ?? n;
  const same = choice === current && (choice !== "lock" || (pick === locked && back === d.target.rollback));
  const version = choice === "lock" ? pick : d.channels[choice];
  const newer = version ? count(d, (v) => compareVersions(v, version) > 0) : 0;

  const save = async () => {
    const ok = await a.run(async () => {
      if (choice === "lock") await adm().setUpdateTarget(pick, back);
      else {
        if (choice !== d.server_channel) await adm().setServerChannel(choice);
        if (d.stored) await adm().setUpdateTarget(null);
      }
      return true;
    });
    // one of two calls may have gone through: the page shows what holds now
    onDone();
    if (!ok) return setRound((r) => r + 1);
    toast(choice === "lock" ? `Every computer stays on ${pick}${back ? ", and newer ones go back to it" : ""}.` : `Everybody gets ${KIND[choice]}.`);
    onClose();
  };

  const radio = (c: Choice, label: string) => (
    <label class="pick-row">
      <input type="radio" name="update-choice" checked={choice === c} onChange={() => setChoice(c)} data-testid={"choice-" + c} />
      <span>{label}</span>
    </label>
  );

  let what = null;
  if (same) what = <p class="muted">This is how it is now.</p>;
  else if (choice === "main")
    what = (
      <p>
        Computers install {d.channels.main ?? "the next finished version"}. {newer > 0 && `${run(newer)} a newer version and ${newer === 1 ? "stays" : "stay"} on it until a finished version passes it.`}
      </p>
    );
  else if (choice === "beta")
    what =
      d.channels.beta && d.channels.beta !== d.channels.main ? (
        <p>
          <strong>Give everybody test versions?</strong> {plural(following, "computer")} {following === 1 ? "installs" : "install"} {d.channels.beta}, which is not finished.
        </p>
      ) : (
        <p>
          <strong>Give everybody test versions?</strong> There is no test version right now. {plural(following, "computer")} will install the next one as soon as it is published, finished or not.
        </p>
      );
  else if (pick)
    what = back ? (
      <p>
        <strong>
          Take all {plural(n, "computer")} to {pick}?
        </strong>{" "}
        {run(newer)} a newer version and {newer === 1 ? "goes" : "go"} back to it. A computer never goes below the oldest version it can go back to, so some may refuse; computers older than 0.11 do not go back.
        New updates stop for everybody until you choose something else here.
      </p>
    ) : (
      <p>
        <strong>
          Lock all {plural(n, "computer")} to {pick}?
        </strong>{" "}
        {run(newer)} a newer version and {newer === 1 ? "stays" : "stay"} on it. New updates stop for everybody until you remove the lock.
      </p>
    );

  const off = same || (choice === "lock" && !pick);
  return (
    <Dialog
      title="What should everybody get?"
      onClose={() => !a.busy && onClose()}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            Cancel
          </button>
          {off ? (
            <button class="btn" disabled>
              Save
            </button>
          ) : choice === "main" ? (
            <button class="btn primary" disabled={a.busy} onClick={save} data-testid="server-channel-save">
              {a.busy && <Spinner />} Save
            </button>
          ) : (
            <HoldButton
              key={`${choice}${pick}${back}${round}`}
              label={choice === "beta" ? "Hold to switch to test versions" : back ? "Hold to roll back" : "Hold to lock"}
              busyLabel="Saving…"
              onDone={save}
            />
          )}
        </>
      }
    >
      <div class="stack" data-testid="update-target">
        <fieldset class="picks">
          <legend>Everybody gets</legend>
          {radio("main", "Finished versions (recommended)")}
          {radio("beta", "Test versions too")}
          {radio("lock", "Stay on one version")}
          {choice === "lock" && (
            <div class="stack lockpick">
              <select class="input" value={pick} onChange={(e) => setPick((e.target as HTMLSelectElement).value)} aria-label="Version to stay on" data-testid="target-pick">
                <option value="">Choose a version…</option>
                {d.available.map((v) => (
                  <option key={v.version} value={v.version}>
                    {v.version} {v.plain ? "(finished)" : "(test)"}
                    {v.windows === false && " Linux only"}
                  </option>
                ))}
              </select>
              <label class="pick-row">
                <input type="checkbox" checked={back} onChange={(e) => setBack((e.target as HTMLInputElement).checked)} data-testid="target-rollback" />
                <span>Computers with a newer version go back to it (roll back)</span>
              </label>
            </div>
          )}
        </fieldset>
        <div data-testid="update-what" aria-live="polite">
          {what}
        </div>
        {!same && <p class="muted small">Computers pick it up the next time they talk to the server. One with automatic updates switched off shows it and waits for the person.</p>}
        {a.error && <ErrorBox error={a.error} what="Could not change it" />}
      </div>
    </Dialog>
  );
}

/** The oldest version whose computers may upload changes (DESIGN section 58). */
function MinimumToSync({ d, f, reload }: { d: UpdateTargetState; f: NonNullable<UpdateTargetState["commit_floor"]>; reload: () => void }) {
  const at = f.main_default ? f.main_options.indexOf(f.main_default) : -1;
  const older = at >= 0 ? f.main_options.slice(at + 1) : [];
  const chosen = f.main_chosen ?? "";
  // what was picked and not yet agreed to
  const [ask, setAsk] = useState<string | null>(null);
  const a = useAction();
  const floor = d.server_channel === "beta" ? f.beta : f.main;
  return (
    <details class="card tile">
      <summary>
        <span>Oldest version that may upload</span> <span class="muted mono">{floor ?? "none"}</span>
      </summary>
      <div class="stack" data-testid="commit-floor">
        <p>A computer with an older version can still download changes, but cannot upload until it updates.</p>
        <label class="field" for="min-main">
          For computers that get finished versions
          <select id="min-main" class="input" value={chosen} disabled={!f.main_default} onChange={(e) => {
              const el = e.target as HTMLSelectElement;
              setAsk(el.value);
              el.value = chosen; // it changes when it is agreed to
            }} data-testid="min-main-pick">
            <option value="">One release behind the newest ({f.main_default ?? "nothing published"})</option>
            {older.map((v) => (
              <option key={v} value={v}>
                {v}
              </option>
            ))}
          </select>
        </label>
        {chosen !== "" && (
          <Banner level="warn" title="Older versions are allowed">
            Older versions may have known issues and can cause problems when they sync with newer computers.
          </Banner>
        )}
        <p data-testid="min-beta">Computers that get test versions must run the newest one ({f.beta ?? "nothing published"}).</p>
        <p class="muted small">Staying on one version also lowers the oldest version that may upload to that one.</p>
      </div>
      {ask !== null && <FloorDialog d={d} current={f.main} next={ask || f.main_default!} value={ask} busy={a.busy} error={a.error} onClose={() => (a.clear(), setAsk(null))} onSave={async () => {
            const ok = await a.run(async () => (await adm().setMinMainVersion(ask === "" ? null : ask), true));
            if (ok) {
              toast(`Computers must run ${ask || f.main_default} or newer to upload changes.`);
              setAsk(null);
              reload();
            }
            return !!ok;
          }} />}
    </details>
  );
}

function FloorDialog(p: { d: UpdateTargetState; current: string | null; next: string; value: string; busy: boolean; error: Error | null; onClose: () => void; onSave: () => Promise<boolean> }) {
  const [round, setRound] = useState(0);
  const save = async () => {
    if (!(await p.onSave())) setRound((r) => r + 1);
  };
  // raising it stops computers from uploading; lowering it only allows more
  const raises = !p.current || compareVersions(p.next, p.current) > 0;
  const stopped = count(p.d, (v) => compareVersions(v, p.next) < 0, true);
  return (
    <Dialog
      title={`Require ${p.next} or newer to upload?`}
      onClose={() => !p.busy && p.onClose()}
      footer={
        <>
          <button class="btn" onClick={p.onClose} disabled={p.busy}>
            Cancel
          </button>
          {raises ? (
            <HoldButton key={round} label="Hold to require it" busyLabel="Saving…" onDone={save} />
          ) : (
            <button class="btn primary" disabled={p.busy} onClick={save}>
              {p.busy && <Spinner />} Allow it
            </button>
          )}
        </>
      }
    >
      <div class="stack" data-testid="floor-dialog">
        <p>
          {stopped === 0
            ? "No computer runs anything older, so none is stopped now."
            : `${plural(stopped, "computer")} ${stopped === 1 ? "runs" : "run"} something older and cannot upload changes until ${stopped === 1 ? "it updates" : "they update"}.`}
          {!raises && " This lets older versions upload than before."}
        </p>
        {p.error && <ErrorBox error={p.error} what="Could not change it" />}
      </div>
    </Dialog>
  );
}

function ByVersion({ d }: { d: UpdateTargetState }) {
  const target = d.target.source === "set" ? d.target.version : null;
  const note = (c: Row) => {
    const v = c.version;
    const to = targetOf(d, c);
    if (!v || !to || v === to) return "";
    if (compareVersions(v, to) < 0) return "not updated yet";
    if (!target) return "newer than what everybody gets";
    return d.target.rollback ? "newer than the chosen version, goes back to it" : "newer than the chosen version, stays as it is";
  };
  return (
    <details class="card tile">
      <summary>
        <span>Computers by version</span> <span class="muted">{plural(total(d), "computer")}</span>
      </summary>
      <div data-testid="by-version">
        {d.devices_by_version.length === 0 && <span class="muted">No computers yet.</span>}
        {d.devices_by_version.map((c) => (
          <div key={(c.version ?? "?") + (c.os ?? "")}>
            <span class="mono">{c.version ?? "unknown (older than 0.11)"}</span>
            {c.os === "windows" && " (Windows)"}
            <LinuxOnly v={c.version} />: {c.count}
            {note(c) && <span class="muted small"> ({note(c)})</span>}
          </div>
        ))}
      </div>
    </details>
  );
}
