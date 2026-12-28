import { useState } from "preact/hooks";
import type { Group, GroupAccount, GroupProfile, MemberChange } from "../../../adminapi/backup";
import { Email } from "../../../email";
import { bytes, plural } from "../../../format";
import { ListFoot, SearchBox, useList } from "../../../list";
import { go, toast, useAsync, useRoute } from "../../../store";
import { Dialog, Empty, ErrorBox, Loading, PageHead, Spinner } from "../../../ui";
import { Pending, Review, RuleFields, adm, parseRules, ruleText, type RuleText } from "./shared";
import { GIB, rulesSentence } from "./words";
import { StorageBar } from "../StorageBar";

const LIST = "/admin/backup/groups";
const members = (g: Group) => `${plural(g.accounts, "account")}, ${plural(g.profiles, "profile")}`;

export function Groups() {
  const { query } = useRoute();
  const id = query.get("g");
  if (id === "new") return <NewGroup />;
  if (id) return <GroupPage key={id} id={id} />;
  return <GroupList />;
}

function GroupList() {
  const [q, setQ] = useState("");
  const [tick, setTick] = useState(0);
  const list = useList<{ q: string }, Group>((p, cursor) => adm().groups({ q: p.q.trim(), cursor }), { q });
  const rows = list.rows ?? [];
  return (
    <>
      <PageHead title="Backup groups" sub="Accounts and profiles in a group all keep the same versions.">
        <a class="btn primary" href={"#" + LIST + "?g=new"}>
          New group
        </a>
      </PageHead>
      <Pending tick={tick} onCancelled={() => (setTick(tick + 1), list.reload())} />
      {(rows.length > 0 || q !== "") && <SearchBox label="Search groups" value={q} onInput={setQ} />}
      {list.error && <ErrorBox error={list.error} retry={list.reload} what="Could not load the groups" />}
      {list.loading && !list.rows && <Loading what="Loading groups…" />}
      {!list.loading && !list.error && rows.length === 0 && (
        <Empty title={q ? "No group matches" : "No groups yet"}>
          <p>{q ? "Clear the search to see every group." : "Choose New group to give several accounts or profiles the same backup settings."}</p>
        </Empty>
      )}
      <ul class="bk-list">
        {rows.map((g) => (
          <li key={g.id} class="card pad" data-testid="bk-group">
            <h2 class="bk-title">
              <a href={"#" + LIST + "?g=" + g.id}>{g.name}</a>
            </h2>
            <p class="small">
              {rulesSentence(g.rules)}
            </p>
            <p class="muted small">
              {members(g)}
              {g.limit_bytes !== null && <> · storage limit {bytes(g.limit_bytes)} per account</>}
            </p>
          </li>
        ))}
      </ul>
      {rows.length > 0 && <ListFoot shown={rows.length} total={list.total} onMore={list.next ? list.more : undefined} busy={list.loading} />}
    </>
  );
}

/** Name, the six numbers and the optional limit, as typed. */
export function useGroupForm(g?: Group) {
  const [name, setName] = useState(g?.name ?? "");
  const [rules, setRules] = useState<RuleText>(() => ruleText(g?.rules ?? { keep_last: 10, keep_hourly: 24, keep_daily: 14, keep_weekly: 8, keep_monthly: 12, keep_yearly: 2 }));
  const first = g?.limit_bytes == null ? "" : String(+(g.limit_bytes / GIB).toFixed(3));
  const [limit, setLimit] = useState(first);
  const parsed = parseRules(rules);
  const limitBytes = limit.trim() === "" ? null : Math.round(Number(limit) * GIB);
  const limitOk = limitBytes === null || (limitBytes >= 100 * 1024 * 1024 && limitBytes <= 10240 * GIB);
  const draft = name.trim() && typeof parsed !== "string" && limitOk ? { name: name.trim(), rules: parsed, limit_bytes: limitBytes } : null;
  const dirty = !g || name !== g.name || limit !== first || JSON.stringify(rules) !== JSON.stringify(ruleText(g.rules));
  const fields = (
    <>
      <label class="field bk-narrow">
        <span class="lbl">Name of the group</span>
        <input class="input" maxLength={60} value={name} onInput={(e) => setName((e.target as HTMLInputElement).value)} />
      </label>
      <RuleFields value={rules} onChange={setRules} prefix="group" />
      <label class="field bk-narrow">
        <span class="lbl">Storage limit for each account in the group (GB), empty for none</span>
        <input class="input" type="number" min={0} step="any" value={limit} onInput={(e) => setLimit((e.target as HTMLInputElement).value)} />
      </label>
      {!limitOk && <p class="impact bad">Enter a limit from 0.1 to 10240 GB, or leave it empty.</p>}
    </>
  );
  return { fields, draft, dirty };
}

function NewGroup() {
  const f = useGroupForm();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const create = async () => {
    setBusy(true);
    setError(null);
    try {
      const g = await adm().createGroup(f.draft!);
      toast("Group made. Now add accounts or profiles to it.");
      go(LIST + "?g=" + g.id);
    } catch (e) {
      setError(e as Error);
      setBusy(false);
    }
  };
  return (
    <>
      <PageHead title="New group" sub="A new group has no members, so making it deletes nothing." crumbs={[{ label: "Backup groups", href: "#" + LIST }, { label: "New group" }]} />
      <form
        class="card pad"
        onSubmit={(e) => {
          e.preventDefault();
          if (f.draft) void create();
        }}
      >
        {f.fields}
        {error && <ErrorBox error={error} what="Could not make the group" />}
        <div class="row">
          <button type="submit" class="btn primary" disabled={!f.draft || busy}>
            {busy && <Spinner />} Make the group
          </button>
          <a class="btn" href={"#" + LIST}>
            Back
          </a>
        </div>
        {!f.draft && <p class="muted small">Give the group a name to make it.</p>}
      </form>
    </>
  );
}

/** The group's storage: one colour per account, the largest first. */
function GroupStorageCard({ g }: { g: Group }) {
  const q = useAsync(() => adm().groupStorage(g.id), [g.id, g.accounts, g.profiles]);
  if (q.error) return <ErrorBox error={q.error} retry={q.reload} what="Could not load the storage" />;
  if (!q.data) return <Loading what="Counting the storage…" />;
  const rows = [
    ...q.data.accounts.map((a) => ({ key: a.id, label: a.name, bytes: a.bytes, href: `#/admin/accounts/${a.id}` })),
    ...q.data.profiles.map((p) => ({ key: p.id, label: `${p.name} (${p.account_name})`, bytes: p.bytes, href: `#/admin/accounts/${p.account_id}/${p.id}` })),
  ].sort((a, b) => b.bytes - a.bytes || a.label.localeCompare(b.label));
  if (rows.length === 0) return null;
  const top = rows.slice(0, 5);
  const others = rows.slice(5).reduce((n, r) => n + r.bytes, 0);
  const color = (i: number) => String(i + 1);
  const segments = top.map((r, i) => ({ key: r.key, label: r.label, bytes: r.bytes, color: color(i) }));
  if (rows.length > 5) segments.push({ key: "others", label: `${rows.length - 5} more`, bytes: others, color: "other" });
  return (
    <section class="card pad storage-card" data-testid="storage-group">
      <h2>Storage</h2>
      <p class="storage-head">
        <strong>{bytes(rows.reduce((n, r) => n + r.bytes, 0))}</strong> used by this group
      </p>
      <StorageBar segs={segments} title={`Storage of the group ${g.name}`} />
      <ul class="srows">
        {rows.map((r, i) => (
          <li key={r.key} data-testid="storage-member">
            <a href={r.href}>
              <span class="name">{r.label}</span>
              <span class="size">{bytes(r.bytes)}</span>
              <StorageBar small segs={[{ key: r.key, label: r.label, bytes: r.bytes, color: i < 5 ? color(i) : "other" }]} scale={Math.max(1, rows[0]!.bytes)} title={r.label} />
            </a>
          </li>
        ))}
      </ul>
    </section>
  );
}

function GroupPage({ id }: { id: string }) {
  const q = useAsync(() => adm().group(id), [id]);
  const [tick, setTick] = useState(0);
  const changed = () => {
    setTick((n) => n + 1);
    q.reload();
  };
  const crumbs = [{ label: "Backup groups", href: "#" + LIST }, { label: q.data?.name ?? "Group" }];
  return (
    <>
      <PageHead title={q.data?.name ?? "Backup group"} sub={q.data ? members(q.data) : undefined} crumbs={crumbs} />
      <Pending tick={tick} only={id} onCancelled={changed} />
      {q.error && (
        <>
          <ErrorBox error={q.error} retry={q.reload} what="Could not load the group" />
          <p>
            <a href={"#" + LIST}>Back to all groups</a>
          </p>
        </>
      )}
      {!q.data && !q.error && <Loading what="Loading the group…" />}
      {q.data && !q.error && (
        <>
          <Settings key={q.data.version} g={q.data} onSaved={changed} />
          <GroupStorageCard key={"s" + tick} g={q.data} />
          <Members key={"a" + tick} g={q.data} kind="accounts" onChanged={changed} />
          <Members key={"p" + tick} g={q.data} kind="profiles" onChanged={changed} />
          <Delete g={q.data} />
        </>
      )}
    </>
  );
}

function Settings({ g, onSaved }: { g: Group; onSaved: () => void }) {
  const f = useGroupForm(g);
  return (
    <section class="card pad" aria-label="Settings of the group">
      {f.fields}
      {f.dirty && f.draft ? (
        <Review
          testid="group-review"
          label="Save the group"
          change={{ kind: "group", id: g.id, ...f.draft }}
          onSave={async (confirm) => {
            await adm().updateGroup(g.id, f.draft!, g.version, confirm);
            toast("Group saved.");
            onSaved();
          }}
        />
      ) : (
        <p class="muted small">Change a number to see what it would delete and to save it.</p>
      )}
    </section>
  );
}

type Member = { id: string; name: string; about: string; own: boolean };
const asAccount = (a: GroupAccount): Member => ({ id: a.id, name: a.name, about: a.emails.join(", "), own: a.own_values });
const asProfile = (p: GroupProfile): Member => ({ id: p.id, name: p.name, about: p.account.name, own: false });
const MAX = 200;

function Picker({ rows, picked, onChange }: { rows: Member[]; picked: Map<string, Member>; onChange: (m: Map<string, Member>) => void }) {
  return (
    <ul class="bk-members">
      {rows.map((m) => (
        <li key={m.id}>
          <label class="bk-check">
            <input
              type="checkbox"
              checked={picked.has(m.id)}
              onChange={(e) => {
                const next = new Map(picked);
                if ((e.target as HTMLInputElement).checked) next.set(m.id, m);
                else next.delete(m.id);
                onChange(next);
              }}
            />
            <span>
              <strong>{m.name}</strong> <span class="muted small">{m.about.includes("@") ? m.about.split(", ").map((v) => (v.includes("@") ? <Email key={v} value={v} /> : v + " ")) : m.about}</span>
              {m.own && <span class="pill info">own settings</span>}
            </span>
          </label>
        </li>
      ))}
    </ul>
  );
}

function Members({ g, kind, onChanged }: { g: Group; kind: "accounts" | "profiles"; onChanged: () => void }) {
  const [q, setQ] = useState("");
  const [picked, setPicked] = useState<Map<string, Member>>(new Map());
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState(false);
  const list = useList<{ q: string }, Member>(
    async (p, cursor) => {
      const query = { q: p.q.trim(), cursor };
      if (kind === "accounts") {
        const r = await adm().groupAccounts(g.id, query);
        return { ...r, rows: r.rows.map(asAccount) };
      }
      const r = await adm().groupProfiles(g.id, query);
      return { ...r, rows: r.rows.map(asProfile) };
    },
    { q },
  );
  const rows = list.rows ?? [];
  const change: MemberChange = kind === "accounts" ? { remove_accounts: [...picked.keys()] } : { remove_profiles: [...picked.keys()] };
  const title = kind === "accounts" ? "Accounts in this group" : "Profiles in this group";
  return (
    <section class="block" aria-label={title}>
      <header>
        <h2>{title}</h2>
      </header>
      <div class="card pad">
        {(rows.length > 0 || q !== "") && <SearchBox label={`Search the ${kind} in this group`} value={q} onInput={setQ} />}
        {list.error && <ErrorBox error={list.error} retry={list.reload} what={`Could not load the ${kind}`} />}
        {list.loading && <Spinner label="Loading" />}
        {!list.loading && !list.error && rows.length === 0 && (
          <p class="muted">{q ? "Nothing matches. Clear the search to see all." : `No ${kind} in this group yet. Choose Add ${kind}.`}</p>
        )}
        <Picker rows={rows} picked={picked} onChange={setPicked} />
        {rows.length > 0 && <ListFoot shown={rows.length} total={list.total} onMore={list.next ? list.more : undefined} busy={list.loading} />}
        <div class="row">
          <button type="button" class="btn" onClick={() => setAdding(true)}>
            Add {kind}…
          </button>
          {picked.size > 0 && (
            <button type="button" class="btn" disabled={picked.size > MAX} onClick={() => setRemoving(true)}>
              Remove {picked.size} from the group…
            </button>
          )}
        </div>
      </div>
      {adding && <Add g={g} kind={kind} onClose={() => setAdding(false)} onDone={onChanged} />}
      {removing && (
        <Dialog title={`Remove ${picked.size} from ${g.name}`} onClose={() => setRemoving(false)} footer={<button class="btn" onClick={() => setRemoving(false)}>Close</button>}>
          <p>{kind === "accounts" ? "These accounts then use their own settings or the default settings." : "These profiles then use their account's settings."}</p>
          <Review
            label="Remove them"
            change={{ kind: "members", id: g.id, ...change }}
            onSave={async (confirm) => {
              await adm().changeMembers(g.id, change, confirm);
              toast("Removed from the group.");
              setRemoving(false);
              onChanged();
            }}
          />
        </Dialog>
      )}
    </section>
  );
}

function Add({ g, kind, onClose, onDone }: { g: Group; kind: "accounts" | "profiles"; onClose: () => void; onDone: () => void }) {
  const [q, setQ] = useState("");
  const [picked, setPicked] = useState<Map<string, Member>>(new Map());
  const [clearOwn, setClearOwn] = useState(false);
  const [selecting, setSelecting] = useState(false);
  const fetch = async (p: { q: string }, cursor: string | null) => {
    const query = { q: p.q.trim(), cursor };
    if (kind === "accounts") {
      const r = await adm().backupAccounts(query);
      return { ...r, rows: r.rows.map(asAccount) };
    }
    const r = await adm().backupProfiles(query);
    return { ...r, rows: r.rows.map((p): Member => ({ id: p.id, name: p.name, about: [p.account.name, ...p.account.emails].join(", "), own: false })) };
  };
  const list = useList<{ q: string }, Member>(fetch, { q });
  const rows = list.rows ?? [];
  const selectAll = async () => {
    setSelecting(true);
    const next = new Map(picked);
    let cursor: string | null = null;
    do {
      const page: Awaited<ReturnType<typeof fetch>> = await fetch({ q }, cursor);
      for (const m of page.rows) if (next.size < MAX) next.set(m.id, m);
      cursor = page.next_cursor;
    } while (cursor && next.size < MAX);
    setPicked(next);
    setSelecting(false);
  };
  const own = [...picked.values()].filter((m) => m.own).length;
  const change: MemberChange = kind === "accounts" ? { add_accounts: [...picked.keys()], clear_own: clearOwn && own > 0 } : { add_profiles: [...picked.keys()] };
  return (
    <Dialog title={`Add ${kind} to ${g.name}`} onClose={onClose} footer={<button class="btn" onClick={onClose}>Close</button>}>
      <SearchBox label={kind === "accounts" ? "Search name or email address" : "Search profile, person or email address"} value={q} onInput={setQ} />
      {list.error && <ErrorBox error={list.error} retry={list.reload} what={`Could not search the ${kind}`} />}
      {list.loading && <Spinner label="Searching" />}
      {!list.loading && !list.error && rows.length === 0 && <p class="muted">Nothing matches. Try part of the name or address.</p>}
      {rows.length > 0 && (
        <div class="row">
          <button type="button" class="btn sm" disabled={selecting} onClick={() => void selectAll()}>
            {selecting && <Spinner />} Select all {list.total > MAX ? `(first ${MAX} of ${list.total})` : `${list.total} matches`}
          </button>
          {picked.size > 0 && (
            <button type="button" class="btn sm" onClick={() => setPicked(new Map())}>
              Clear the selection ({picked.size})
            </button>
          )}
        </div>
      )}
      <div class="bk-scroll">
        <Picker rows={rows} picked={picked} onChange={setPicked} />
        {list.next && (
          <button type="button" class="btn" disabled={list.loading} onClick={list.more}>
            Show more
          </button>
        )}
      </div>
      {own > 0 && (
        <label class="bk-check">
          <input type="checkbox" checked={clearOwn} onChange={(e) => setClearOwn((e.target as HTMLInputElement).checked)} />
          {own === 1 ? "1 of these accounts has its own settings, which win" : `${own} of these accounts have their own settings, which win`} over the group. Clear their own settings.
        </label>
      )}
      {picked.size === 0 ? (
        <p class="muted small">Tick the {kind} to add.</p>
      ) : picked.size > MAX ? (
        <p class="impact bad">At most {MAX} at once.</p>
      ) : (
        <Review
          keeps={g.rules}
          label={`Add ${picked.size}`}
          change={{ kind: "members", id: g.id, ...change }}
          onSave={async (confirm) => {
            await adm().changeMembers(g.id, change, confirm);
            toast(`Added to ${g.name}.`);
            onClose();
            onDone();
          }}
        />
      )}
    </Dialog>
  );
}

function Delete({ g }: { g: Group }) {
  const [open, setOpen] = useState(false);
  const [accounts, setAccounts] = useState<"keep_values" | "default">("keep_values");
  const [profiles, setProfiles] = useState("account");
  const others = useAsync(() => adm().groups({ limit: 200 }), []);
  const how = { accounts, profiles };
  return (
    <section class="block">
      <button type="button" class="btn danger" onClick={() => setOpen(true)}>
        Delete this group…
      </button>
      {open && (
        <Dialog title={`Delete the group ${g.name}`} onClose={() => setOpen(false)} footer={<button class="btn" onClick={() => setOpen(false)}>Close</button>}>
          {g.accounts > 0 && (
            <fieldset class="bk-choice">
              <legend>Its {plural(g.accounts, "account")}</legend>
              <label class="bk-check">
                <input type="radio" name="del-accounts" checked={accounts === "keep_values"} onChange={() => setAccounts("keep_values")} />
                Keep the group's values as their own (deletes nothing)
              </label>
              <label class="bk-check">
                <input type="radio" name="del-accounts" checked={accounts === "default"} onChange={() => setAccounts("default")} />
                Use the default settings
              </label>
            </fieldset>
          )}
          {g.profiles > 0 && (
            <label class="field">
              <span class="lbl">Its {plural(g.profiles, "profile")}</span>
              <select class="input" value={profiles} onChange={(e) => setProfiles((e.target as HTMLSelectElement).value)}>
                <option value="account">Use their account's settings</option>
                {(others.data?.rows ?? [])
                  .filter((o) => o.id !== g.id)
                  .map((o) => (
                    <option key={o.id} value={o.id}>
                      Move to {o.name}
                    </option>
                  ))}
              </select>
            </label>
          )}
          <Review
            alwaysHold
            label="Delete the group"
            change={{ kind: "delete_group", id: g.id, ...how }}
            onSave={async (confirm) => {
              await adm().deleteGroup(g.id, how, confirm);
              toast("Group deleted.");
              go(LIST);
            }}
          />
        </Dialog>
      )}
    </section>
  );
}
