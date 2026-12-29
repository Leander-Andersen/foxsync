// The person's own problem reports and where they stand, under Account (design section 122).
import { remote, local, isLocal, useAsync } from "../store";
import { Pill, Time } from "../ui";

export function MyReports() {
  const list = useAsync(() => (isLocal() ? local() : remote()).reports(), []);
  const rows = list.data?.reports ?? [];
  if (!rows.length) return null;
  return (
    <section class="block" aria-label="Problem reports" data-testid="my-reports">
      <header>
        <h2>Problem reports you sent</h2>
        <span class="sub">The server's administrator can read them. They are deleted after 90 days.</span>
      </header>
      <ul class="card report-mine">
        {rows.map((r) => (
          <li key={r.number}>
            <strong class="mono">{r.number}</strong> <Pill level={r.done ? "ok" : "info"}>{r.done ? "Done" : "Open"}</Pill>
            <span class="muted small">
              <Time ms={r.at} /> · {r.device}
            </span>
            {r.words && <div class="small wrapany">{r.words}</div>}
          </li>
        ))}
      </ul>
    </section>
  );
}
