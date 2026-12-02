import { useEffect, useState } from "preact/hooks";
import { health, lastSync, variantRows, type Problem, type VRow, type VState } from "../derive";
import { plural, relTime } from "../format";
import { Banner, Chip, Empty, IconCheck, PageHead, Pill, Spinner, Time } from "../ui";
import { backend, isLocal, local, refresh, useAsync, useOverview } from "../store";
import type { Layer, Overview as Ov, ProfileInfo } from "../types";
import { LAYERS } from "../types";

export function Overview({ problems }: { problems: Problem[] }) {
  const { data: ov, loading } = useOverview();
  const [q, setQ] = useState("");
  const [only, setOnly] = useState(false);
  // devices of the account the server lists as waiting for a key; only this computer can be asked to share (local mode)
  const awaiting = useAsync(async () => (isLocal() ? local().awaiting() : []), []);
  useEffect(() => {
    if (!isLocal()) return;
    const t = setInterval(() => document.visibilityState === "visible" && awaiting.reload(), 15_000);
    return () => clearInterval(t);
  }, []);
  if (!ov) return null;
  const profiles = ov.profiles.filter((p) => !p.deleted_at);
  const waiting = awaiting.data ?? [];
  const bad = problems.filter((p) => p.level === "bad").length;
  const rows = profiles.map((p) => ({ p, rows: variantRows(ov, p.id) }));
  const shown = rows.filter(({ p, rows: r }) => (!q || p.name.toLowerCase().includes(q.toLowerCase())) && (!only || health(r, p).level !== "ok"));
  return (
    <>
      <PageHead title="Profiles" sub="Every logical profile, the browsers it runs in, and where it stands.">
        <button class="btn" onClick={() => refresh()} disabled={loading}>
          {loading ? <Spinner label="Refreshing" /> : null} Refresh
        </button>
      </PageHead>

      {isLocal() && waiting.length > 0 && (
        <div style="margin-bottom:12px" data-testid="key-request">
          <Banner level="info" title={waiting.length === 1 ? waiting[0]!.name + " is waiting for an encryption key" : waiting.length + " computers are waiting for an encryption key"}>
            A new computer you approved cannot read your profiles until you share the key from here. Open Devices, choose Share key, and type the fingerprint shown on the new computer.
            <div style="margin-top:8px">
              <a class="btn primary" href="#/devices">
                Share key…
              </a>
            </div>
          </Banner>
        </div>
      )}
      {problems.length === 0 ? (
        <Banner level="ok" title={profiles.length ? "Everything is in sync" : "Nothing to sync yet"}>
          {profiles.length
            ? "No conflicts, nothing waiting, every device checked in recently."
            : "Link a profile from this computer to get started."}
        </Banner>
      ) : (
        <section aria-labelledby="needs-attention">
          <Banner level={bad ? "bad" : "warn"} title={`${plural(problems.length, "thing")} need${problems.length === 1 ? "s" : ""} attention`}>
            Fix these first; the profile list below shows where each one comes from.
          </Banner>
          <h2 id="needs-attention" class="sr">Needs attention</h2>
          <div class="card" style="margin-top:12px">
            <ul class="problems">
              {problems.map((p) => (
                <li key={p.id}>
                  <span class={"sev " + p.level} role="img" aria-label={p.level === "bad" ? "problem" : "warning"} />
                  <div class="body">
                    <div class="t">{p.title}</div>
                    <div class="muted small">{p.detail}</div>
                  </div>
                  {p.href && (
                    <a class="btn sm" href={p.href}>
                      {p.action ?? "Open"}
                    </a>
                  )}
                </li>
              ))}
            </ul>
          </div>
        </section>
      )}

      <section class="block" aria-label="Profiles">
        {profiles.length > 4 && (
          <div class="toolbar">
            <input class="input" type="search" placeholder="Search profiles" aria-label="Search profiles" value={q} onInput={(e) => setQ((e.target as HTMLInputElement).value)} />
            <label class="row small">
              <input type="checkbox" checked={only} onChange={(e) => setOnly((e.target as HTMLInputElement).checked)} /> Only those needing attention
            </label>
          </div>
        )}
        {profiles.length === 0 ? (
          <Empty title="No profiles yet">
            <p>
              A profile appears here once a computer links one.{" "}
              {isLocal() ? (
                <>
                  Go to <a href="#/local">This computer</a>, pick a Firefox or Waterfox profile and choose "Link".
                </>
              ) : (
                <>
                  On a computer, run <code>foxsync enroll --server {location.origin}</code>, approve it under <a href="#/devices">Devices</a>, then <code>foxsync link &lt;profile&gt; --new "Name"</code>.
                </>
              )}
            </p>
          </Empty>
        ) : shown.length === 0 ? (
          <Empty title="No profile matches">
            <p>Clear the search or the filter to see all {profiles.length} profiles.</p>
          </Empty>
        ) : (
          <div class="stack">
            {shown.map(({ p, rows: r }) => (
              <ProfileCard key={p.id} p={p} rows={r} ov={ov} />
            ))}
          </div>
        )}
      </section>
    </>
  );
}

const STATE_UI: Record<VState, { level: "ok" | "warn" | "bad" | "info" | "neutral"; text: string }> = {
  conflict: { level: "bad", text: "Conflicts" },
  guard: { level: "bad", text: "Opened with wrong browser" },
  pending: { level: "warn", text: "Changes waiting" },
  never: { level: "warn", text: "Not synced yet" },
  open: { level: "info", text: "Open now" },
  synced: { level: "ok", text: "In sync" },
};

export function VariantState({ r }: { r: VRow }) {
  const u = STATE_UI[r.state];
  const extra: string[] = [];
  if (r.state === "pending" && r.v.in_use) extra.push("applies when the browser closes");
  return (
    <>
      {r.state !== "conflict" && <Pill level={u.level}>{u.text}</Pill>}
      {r.v.in_use && r.state !== "open" && <Pill level="info">Open now</Pill>}
      {r.v.conflicts > 0 && <Pill level="bad">{plural(r.v.conflicts, "conflict")}</Pill>}
      {extra.map((t) => (
        <span key={t} class="muted small">
          {t}
        </span>
      ))}
    </>
  );
}

function ProfileCard({ p, rows, ov }: { p: ProfileInfo; rows: VRow[]; ov: Ov }) {
  const h = health(rows, p);
  const fams = new Set<string>();
  rows.forEach((r) => fams.add(r.v.family));
  (["firefox", "waterfox"] as Layer[]).forEach((l) => p.layers[l]?.head && fams.add(l));
  const t = lastSync(rows);
  const total = LAYERS.reduce((n, l) => n + (p.layers[l]?.commits ?? 0), 0);
  const last = Math.max(0, ...LAYERS.map((l) => p.layers[l]?.last_commit_at ?? 0));
  const need = ov.keys?.needs.find((n) => n.profile_id === p.id);
  return (
    <article class={"card pcard" + (need ? " needkey" : "")} aria-label={p.name}>
      <header>
        <h3>
          <a href={`#/profile/${p.id}`}>{p.name}</a>
        </h3>
        {(["firefox", "waterfox"] as const).map((f) => (
          <Chip key={f} family={f} absent={!fams.has(f)} />
        ))}
        <span class="right">
          <Pill level={h.level}>
            {h.level === "ok" && <IconCheck />} {h.label}
          </Pill>
        </span>
      </header>
      {need && (
        <p class="needkey-note small" role="note">
          <strong>Locked on this computer.</strong> This profile is encrypted with key <code>{need.key_id.slice(-8)}</code>, which this computer does not have, so it is skipped here. Share the key from a device that has it (Devices, Share key) or run <code>foxsync unlock --recovery-key -</code>.
        </p>
      )}
      <div class="vrows">
        {rows.length === 0 ? (
          <div class="vrow muted" style="display:block">
            No device reports this profile yet. {backend.mode === "remote" ? "Devices report after their next sync." : "Run Sync now on the profile page."}
          </div>
        ) : (
          rows.map((r) => (
            <div class="vrow" key={r.device.id + r.v.family + r.v.local_name}>
              <div>
                <Chip family={r.v.family} />
              </div>
              <div>
                <div class="dev">{r.device.name}</div>
                <div class="muted small">{r.v.local_name}</div>
              </div>
              <div class="st">
                <VariantState r={r} />
                <span class="muted small">
                  synced <Time ms={r.v.last_push_at} />
                </span>
              </div>
            </div>
          ))
        )}
      </div>
      <footer>
        <span>
          Last sync: <strong>{t ? relTime(t, ov.now) : "never"}</strong>
        </span>
        <span>
          Server: {plural(total, "version")}
          {last ? `, last change ${relTime(last, ov.now)}` : ""}
        </span>
        <span>{rows.length ? `${plural(new Set(rows.map((r) => r.device.id)).size, "device")}` : "no devices"}</span>
      </footer>
    </article>
  );
}
