// Where an account's stored bytes are, per profile and browser, and "Clean up now" for it (DESIGN section 110).
import { bytes, familyName, localTime, plural } from "../../format";
import { remote, toast, useAsync } from "../../store";
import type { AccountStorage } from "../../adminapi/backup";
import { ErrorBox, HoldButton, Loading, PageHead } from "../../ui";
import { StorageBar, type Seg } from "./StorageBar";

const adm = () => remote().admin;

type Part = AccountStorage["parts"][number];
const add = (parts: Part[]) => parts.reduce((t, p) => ({ now: t.now + p.now, older: t.older + p.older, freeable: t.freeable + p.freeable }), { now: 0, older: 0, freeable: 0 });
const totalOf = (t: { now: number; older: number; freeable: number }) => t.now + t.older + t.freeable;
const segs = (t: { now: number; older: number; freeable: number }): Seg[] => [
  { key: "now", label: "In use now", bytes: t.now, color: "now" },
  { key: "older", label: "Older versions", bytes: t.older, color: "older" },
  { key: "freeable", label: "Clean-up would free", bytes: t.freeable, color: "freeup" },
];
const layerName = (l: string) => (l === "common" ? "Shared by all browsers" : l === "mapped" ? "Shared by some browsers" : `Only ${familyName(l)}`);

function CleanUp({ s, profile, free, count, onDone }: { s: AccountStorage; profile: string | null; free: number; count: number; onDone: () => void }) {
  if (s.newer_rules) return <p class="impact">A newer foxsync set the backup rules, so this version cleans nothing up.</p>;
  return (
    <div class="cleanup" data-testid="cleanup">
      <p>
        {count > 0 ? (
          <>
            Cleaning up now deletes <strong>{plural(count, "old version")}</strong> and frees <strong>{bytes(free)}</strong>. What is in use now stays. This cannot be undone. Room taken less than a day ago comes back a day later.
          </>
        ) : (
          "Nothing to clean up: the backup settings keep every version there is."
        )}
      </p>
      {s.waiting_until && <p class="muted small">A recent change of the settings still waits: more can go only from {localTime(s.waiting_until)}.</p>}
      {count > 0 && (
        <HoldButton
          // a new button after each run
          key={`${free}:${count}`}
          label="Hold to clean up"
          busyLabel="Cleaning up…"
          onDone={async () => {
            try {
              const r = await adm().cleanup(s.account.id, profile);
              // what was stored less than a day ago is removed a day after (an upload still running may need it)
              const freed = r.bytes_before - r.bytes_after;
              const later = free - freed;
              toast(`Cleanup done: ${plural(r.snapshots_removed, "version")} deleted, ${bytes(freed)} freed now.${later > 0 ? ` Another ${bytes(later)} goes within a day.` : ""}`);
            } catch (e) {
              toast((e as Error).message);
            }
            onDone();
          }}
        />
      )}
    </div>
  );
}

function useStorage(id: string) {
  return useAsync(() => adm().accountStorage(id), [id]);
}

/** On the account's page: the whole account, then its profiles, largest first. */
export function AccountStorageCard({ id }: { id: string }) {
  const q = useStorage(id);
  const s = q.data;
  if (q.error && !s) return <ErrorBox error={q.error} retry={q.reload} what="Could not load the storage" />;
  if (!s) return <Loading what="Counting the storage…" />;
  const all = add(s.parts);
  // uploads that were never finished are counted until the nightly clean-up drops them
  const loose = Math.max(0, s.used_bytes - totalOf(all));
  const room = s.limit_bytes === null ? 0 : Math.max(0, s.limit_bytes - s.used_bytes);
  const list: Seg[] = segs(all);
  if (loose > 0) list.push({ key: "loose", label: "Not used, goes within a day", bytes: loose, color: "other" });
  if (s.limit_bytes !== null) list.push({ key: "room", label: "Free", bytes: room, color: "room" });
  const rows = s.profiles.map((p) => ({ ...p, t: add(s.parts.filter((x) => x.profile_id === p.id)) })).sort((a, b) => totalOf(b.t) - totalOf(a.t) || a.name.localeCompare(b.name));
  const biggest = Math.max(1, ...rows.map((r) => totalOf(r.t)));
  return (
    <section class="card pad storage-card" data-testid="storage-account">
      <h2>Storage</h2>
      <p class="storage-head">
        <strong>{bytes(s.used_bytes)}</strong> {s.limit_bytes === null ? "used" : <>of {bytes(s.limit_bytes)} used</>}
      </p>
      <StorageBar segs={list} title={`Storage of ${s.account.name}`} />
      {rows.length > 0 && (
        <ul class="srows">
          {rows.map((p) => (
            <li key={p.id} data-testid="storage-profile">
              <a href={`#/admin/accounts/${s.account.id}/${p.id}`}>
                <span class="name">
                  {p.name}
                  {p.deleted && <span class="muted small"> (deleted)</span>}
                </span>
                <span class="size">{bytes(totalOf(p.t))}</span>
                <StorageBar small segs={segs(p.t)} scale={biggest} title={p.name} />
              </a>
            </li>
          ))}
        </ul>
      )}
      <CleanUp s={s} profile={null} free={all.freeable} count={s.removable} onDone={q.reload} />
    </section>
  );
}

/** #/admin/accounts/<account>/<profile> */
export function ProfileStoragePage({ account, profile }: { account: string; profile: string }) {
  const q = useStorage(account);
  const s = q.data;
  const p = s?.profiles.find((x) => x.id === profile);
  const crumbs = [
    { label: "Admin", href: "#/admin" },
    { label: "Accounts", href: "#/admin/accounts" },
    { label: s?.account.name ?? "Account", href: `#/admin/accounts/${account}` },
    { label: p?.name ?? "Profile" },
  ];
  if (q.error && !s)
    return (
      <>
        <PageHead title="Profile" crumbs={crumbs} />
        <ErrorBox error={q.error} retry={q.reload} what="Could not load the storage" />
      </>
    );
  if (!s) return <Loading what="Counting the storage…" />;
  if (!p)
    return (
      <>
        <PageHead title="Profile" crumbs={crumbs} />
        <p>This account has no such profile.</p>
      </>
    );
  const parts = s.parts.filter((x) => x.profile_id === p.id).sort((a, b) => totalOf(b) - totalOf(a));
  const all = add(parts);
  const biggest = Math.max(1, ...parts.map(totalOf));
  return (
    <>
      <PageHead title={p.name} crumbs={crumbs} sub={`A profile of ${s.account.name}: ${plural(p.versions, "version")} kept.`} />
      <section class="card pad storage-card" data-testid="storage-one">
        <h2>Storage</h2>
        <p class="storage-head">
          <strong>{bytes(totalOf(all))}</strong> used
        </p>
        <StorageBar segs={segs(all)} title={`Storage of ${p.name}`} />
        {parts.length > 0 && (
          <ul class="srows">
            {parts.map((x) => (
              <li key={x.layer} data-testid="storage-part">
                <div>
                  <span class="name">{layerName(x.layer)}</span>
                  <span class="size">{bytes(totalOf(x))}</span>
                  <StorageBar small segs={segs(x)} scale={biggest} title={layerName(x.layer)} />
                </div>
              </li>
            ))}
          </ul>
        )}
        <p class="muted small">The data is encrypted: the server knows sizes per browser, not what is bookmarks, history or extensions.</p>
        <CleanUp s={s} profile={p.id} free={all.freeable} count={p.removable} onDone={q.reload} />
      </section>
    </>
  );
}
