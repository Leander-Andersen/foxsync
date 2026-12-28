import { useState } from "preact/hooks";
import type { Group, ProfileDetail, ProfileRow, Rows } from "../../../adminapi/backup";
import { Email } from "../../../email";
import { bytes, localTime, plural } from "../../../format";
import { ListFoot, SearchBox, useList } from "../../../list";
import { ApiError } from "../../../backend";
import { setQuery, toast, useAsync, useRoute } from "../../../store";
import { ConfirmDialog, Dialog, Empty, ErrorBox, IconChevron, Loading, PageHead, Spinner, Time } from "../../../ui";
import { useGroupForm } from "./Groups";
import { Pending, Review, RuleFields, adm, parseRules, ruleText, type RuleText } from "./shared";
import { GIB, rulesSentence, sourceWords } from "./words";

type Params = { q: string; group: string; sort: string };

export function Profiles() {
  const { query } = useRoute();
  const params: Params = { q: query.get("q") ?? "", group: query.get("group") ?? "", sort: query.get("sort") ?? "name" };
  const list = useList<Params, ProfileRow>((p, cursor) => adm().backupProfiles({ q: p.q.trim(), group: p.group, sort: p.sort, cursor }), params);
  const groups = useAsync<Rows<Group>>(() => adm().groups({ limit: 200 }), []);
  const [open, setOpen] = useState("");
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [asking, setAsking] = useState(false);
  const [tick, setTick] = useState(0);
  const changed = () => {
    setTick((n) => n + 1);
    list.reload();
    groups.reload();
  };
  const rows = list.rows ?? [];
  const pick = (id: string, on: boolean) => {
    const next = new Set(picked);
    if (on) next.add(id);
    else next.delete(id);
    setPicked(next);
  };
  const all = groups.data?.rows ?? [];

  return (
    <>
      <PageHead title="Backup profiles" sub="Which versions of each synced profile are kept. Open one for its settings." />
      <Pending tick={tick} onCancelled={changed} />
      <div class="bk-bar">
        <SearchBox label="Search profile, person or email address" value={params.q} onInput={(q) => setQuery({ q })} />
        <label class="field">
          <span class="lbl">Group</span>
          <select class="input" aria-label="Group" value={params.group} onChange={(e) => setQuery({ group: (e.target as HTMLSelectElement).value })}>
            <option value="">All</option>
            {all.map((g) => (
              <option key={g.id} value={g.id}>
                {g.name}
              </option>
            ))}
            <option value="none">Not in a group</option>
            <option value="own">Own settings</option>
          </select>
        </label>
        <label class="field">
          <span class="lbl">Sort by</span>
          <select class="input" value={params.sort} onChange={(e) => setQuery({ sort: (e.target as HTMLSelectElement).value })}>
            <option value="name">Profile name</option>
            <option value="owner">Person</option>
            <option value="last">Last changed</option>
          </select>
        </label>
      </div>
      {groups.error && <ErrorBox error={groups.error} retry={groups.reload} what="Could not load the groups" />}
      {list.error && <ErrorBox error={list.error} retry={list.reload} what="Could not load the profiles" />}
      {list.loading && !list.rows && <Loading what="Loading profiles…" />}
      {!list.loading && !list.error && rows.length === 0 && (
        <Empty title={params.q || params.group ? "No profile matches" : "No synced profiles yet"}>
          <p>{params.q || params.group ? "Clear the search, or choose All under Group." : "A profile appears here once a computer has uploaded it."}</p>
        </Empty>
      )}
      {rows.length > 0 && (
        <>
          <div class="bk-all">
            <label class="bk-check">
              <input type="checkbox" checked={rows.every((r) => picked.has(r.id))} onChange={(e) => setPicked(new Set((e.target as HTMLInputElement).checked ? rows.slice(0, 200).map((r) => r.id) : []))} />
              Select all shown
            </label>
            <span class="muted small">Tick profiles to put several into a group at once.</span>
          </div>
          <ul class="bk-list">
            {rows.map((p) => (
              <Tile key={p.id} p={p} open={open === p.id} picked={picked.has(p.id)} groups={all} onPick={(on) => pick(p.id, on)} onToggle={() => setOpen(open === p.id ? "" : p.id)} onChanged={changed} />
            ))}
          </ul>
          <ListFoot shown={rows.length} total={list.total} onMore={list.next ? list.more : undefined} busy={list.loading} />
        </>
      )}
      {picked.size > 0 && (
        // stays at the edge of the screen while something is ticked, also after searching for more
        <div class="bk-selbar card" role="group" aria-label="Selected profiles" data-testid="bk-selbar">
          <strong aria-live="polite">{plural(picked.size, "profile")} selected</strong>
          <button type="button" class="btn primary" disabled={picked.size > 200} onClick={() => setAsking(true)}>
            Put into a group…
          </button>
          <button type="button" class="btn" onClick={() => setPicked(new Set())}>
            Clear
          </button>
          {picked.size > 200 && <span class="small">At most 200 at once.</span>}
        </div>
      )}
      {asking && (
        <PutDialog
          ids={[...picked]}
          groups={all}
          onClose={() => setAsking(false)}
          onMade={() => groups.reload()}
          onDone={() => {
            setAsking(false);
            setPicked(new Set());
            changed();
          }}
        />
      )}
    </>
  );
}

/** The ticked profiles into a group, which can be made right here without losing the ticks. */
function PutDialog({ ids, groups, onClose, onMade, onDone }: { ids: string[]; groups: Group[]; onClose: () => void; onMade: () => void; onDone: () => void }) {
  const [into, setInto] = useState("");
  // a group made here: the list behind the dialog may not have it yet
  const [made, setMade] = useState<Group | null>(null);
  const f = useGroupForm();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const many = ids.length === 1 ? "the profile" : `the ${ids.length} profiles`;
  const all = made && !groups.some((g) => g.id === made.id) ? [...groups, made] : groups;
  const target = all.find((g) => g.id === into);
  const done = (name: string) => {
    toast(`${plural(ids.length, "profile")} put into “${name}”.`);
    onDone();
  };
  const make = async () => {
    setBusy(true);
    setError(null);
    let g: Group | null = null;
    try {
      g = await adm().createGroup(f.draft!);
      await adm().changeMembers(g.id, { add_profiles: ids }, { accept_deletions: false });
      done(g.name);
    } catch (e) {
      if (g) {
        // the group is there; what is left is the usual question, with the numbers
        setMade(g);
        setInto(g.id);
        onMade();
      }
      if (!(g && e instanceof ApiError && e.code === "would_delete")) setError(e as Error);
      setBusy(false);
    }
  };
  return (
    <Dialog title={`Put ${plural(ids.length, "profile")} into a group`} onClose={() => !busy && onClose()} footer={<button class="btn" onClick={onClose}>Close</button>}>
      <label class="field">
        Group
        <select class="input" value={into} disabled={busy} onChange={(e) => setInto((e.target as HTMLSelectElement).value)}>
          <option value="">Choose a group…</option>
          <option value="new">New group…</option>
          {all.map((g) => (
            <option key={g.id} value={g.id}>
              {g.name}
            </option>
          ))}
        </select>
      </label>
      {into === "new" && (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (f.draft && !busy) void make();
          }}
        >
          {f.fields}
          <div class="row">
            <button type="submit" class="btn primary" disabled={!f.draft || busy}>
              {busy && <Spinner />} Make the group and put {many} in
            </button>
          </div>
          {!f.draft && <p class="muted small">Give the group a name to make it.</p>}
        </form>
      )}
      {error && <ErrorBox error={error} what={made ? "The group is made, but the profiles are not in it yet" : "Could not make the group"} />}
      {target && (
        <>
          <p>
            {made?.id === target.id ? "The group is made. " : ""}The profiles then keep what the group <strong>{target.name}</strong> says, whatever their account says.
          </p>
          <Review
            keeps={target.rules}
            label={`Put ${plural(ids.length, "profile")} in`}
            change={{ kind: "members", id: target.id, add_profiles: ids }}
            onSave={async (confirm) => {
              await adm().changeMembers(target.id, { add_profiles: ids }, confirm);
              done(target.name);
            }}
          />
        </>
      )}
    </Dialog>
  );
}

function Tile({ p, open, picked, groups, onPick, onToggle, onChanged }: {
  p: ProfileRow;
  open: boolean;
  picked: boolean;
  groups: Group[];
  onPick: (on: boolean) => void;
  onToggle: () => void;
  onChanged: () => void;
}) {
  return (
    <li class={"card bk-tile" + (open ? " open" : "")} data-testid="bk-profile">
      <div class="bk-line">
        <label class="bk-check">
          <input type="checkbox" checked={picked} aria-label={`Select ${p.name} of ${p.account.name}`} onChange={(e) => onPick((e.target as HTMLInputElement).checked)} />
        </label>
        <button type="button" class="bk-open" aria-expanded={open} onClick={onToggle}>
          <IconChevron class="bk-chev" />
          <span class="bk-name">
            <strong>{p.name}</strong>
            <span class="muted small">
              {p.account.name}
              {p.account.emails[0] && p.account.emails[0] !== p.account.name && (
                <>
                  {" · "}
                  <Email value={p.account.emails[0]} />
                </>
              )}
            </span>
          </span>
          <span class="bk-group small">{p.unreadable ? "Settings unreadable" : sourceWords(p.source, p.group?.name)}</span>
          <span class="bk-num small">{bytes(p.bytes)}</span>
          <span class="bk-num small">{plural(p.versions, "version")}</span>
        </button>
      </div>
      {open && <Details id={p.id} groups={groups} onChanged={onChanged} />}
    </li>
  );
}

function Details({ id, groups, onChanged }: { id: string; groups: Group[]; onChanged: () => void }) {
  const q = useAsync(() => adm().backupProfile(id), [id]);
  const [target, setTarget] = useState<string | null>(null);
  const [own, setOwn] = useState(false);
  const [clean, setClean] = useState(false);
  const d = q.data;
  if (q.error) return <div class="bk-body"><ErrorBox error={q.error} retry={q.reload} what="Could not load this profile" /></div>;
  if (!d) return <div class="bk-body"><Loading what="Loading…" /></div>;
  const current = d.source === "profile_group" ? (d.group?.id ?? "") : "";
  const chosen = target ?? current;
  const done = () => {
    setTarget(null);
    q.reload();
    onChanged();
  };
  return (
    <div class="bk-body" data-testid="bk-details">
      {d.unreadable && <p class="impact bad">A stored setting of this account cannot be read, so nothing of it is deleted. Save its values or group again.</p>}
      <p>
        {rulesSentence(d.rules)} <span class="muted small">(from {sourceWords(d.source, d.group?.name).replace("Group:", "the group").replace("Own settings", "the account's own settings").replace("Default settings", "the default settings")})</span>
      </p>
      <dl class="bk-facts small">
        <dt>Versions</dt>
        <dd>
          {d.versions}
          {d.oldest_at && (
            <>
              , oldest <Time ms={d.oldest_at} />
            </>
          )}
        </dd>
        <dt>Last changed</dt>
        <dd>{d.last_commit_at ? <Time ms={d.last_commit_at} /> : "never"}</dd>
        <dt>Account</dt>
        <dd class="wrapany">
          <a href={`#/admin/accounts/${d.account.id}`}>{d.account.name}</a>
          {d.account.emails.map((e) => (
            <div key={e}>
              <Email value={e} />
            </div>
          ))}
        </dd>
        <dt>Storage</dt>
        <dd>
          {bytes(d.account_used_bytes)} of {bytes(d.limit_bytes)} used by the whole account. The limit comes from the account.
        </dd>
      </dl>
      {d.prune_hold_until && <p class="impact">Settings of this account were tightened. What the new ones delete in addition goes from {localTime(d.prune_hold_until)} at the earliest; until then the earlier ones apply.</p>}
      <label class="field bk-narrow">
        <span class="lbl">Group for this profile</span>
        <select class="input" value={chosen} onChange={(e) => setTarget((e.target as HTMLSelectElement).value)}>
          <option value="">Use the account's settings</option>
          {groups.map((g) => (
            <option key={g.id} value={g.id}>
              {g.name}
            </option>
          ))}
        </select>
      </label>
      {groups.length === 0 && (
        <p class="small">
          There are no groups yet. <a href="#/admin/backup/groups?g=new">Make one</a> to give several profiles the same settings.
        </p>
      )}
      {chosen !== current && (
        <Review
          label="Change the group"
          change={chosen ? { kind: "members", id: chosen, add_profiles: [d.id] } : { kind: "members", id: current, remove_profiles: [d.id] }}
          onSave={async (confirm) => {
            if (chosen) await adm().changeMembers(chosen, { add_profiles: [d.id] }, confirm);
            else await adm().changeMembers(current, { remove_profiles: [d.id] }, confirm);
            toast("Group saved.");
            done();
          }}
        />
      )}
      <div class="row">
        <a class="btn" href={`#/admin/accounts/${d.account.id}/${d.id}`}>
          Storage
        </a>
        <button type="button" class="btn" onClick={() => setOwn(true)}>
          The account's own settings…
        </button>
        <button type="button" class="btn" onClick={() => setClean(true)}>
          Clean up now…
        </button>
      </div>
      {own && <OwnValues d={d} onClose={() => setOwn(false)} onSaved={done} />}
      {clean && <Cleanup d={d} onClose={() => setClean(false)} onDone={done} />}
    </div>
  );
}

function Cleanup({ d, onClose, onDone }: { d: ProfileDetail; onClose: () => void; onDone: () => void }) {
  return (
    <ConfirmDialog
      title={`Clean up ${d.account.name} now?`}
      confirmLabel="Clean up"
      hold="Hold to clean up"
      onClose={onClose}
      onConfirm={async () => {
        const r = await adm().cleanup(d.account.id);
        const waits = r.waiting_until && r.held_by_wait > 0 ? ` ${plural(r.held_by_wait, "more version")} can go only from ${localTime(r.waiting_until)}.` : "";
        toast(`Cleanup done: ${plural(r.snapshots_removed, "version")} deleted, ${bytes(r.bytes_before - r.bytes_after)} freed.${waits}`);
        onDone();
      }}
    >
      <p>Deletes what the saved settings no longer keep, for every profile of this account, right away. This cannot be undone.</p>
      {d.prune_hold_until && <p class="impact">A change of this account still waits, so the earlier rules are used until {localTime(d.prune_hold_until)}.</p>}
    </ConfirmDialog>
  );
}

/** The values one account has of its own: an empty field follows its group or the default. */
function OwnValues({ d, onClose, onSaved }: { d: ProfileDetail; onClose: () => void; onSaved: () => void }) {
  const q = useAsync(() => adm().retention(), []);
  return (
    <Dialog title={`Own settings of ${d.account.name}`} onClose={onClose} footer={<button class="btn" onClick={onClose}>Close</button>}>
      {q.error && <ErrorBox error={q.error} retry={q.reload} what="Could not load the values" />}
      {!q.data && !q.error && <Spinner label="Loading" />}
      {q.data && <OwnForm d={d} cfg={q.data} onSaved={() => (onSaved(), onClose())} />}
    </Dialog>
  );
}

function OwnForm({ d, cfg, onSaved }: { d: ProfileDetail; cfg: Awaited<ReturnType<ReturnType<typeof adm>["retention"]>>; onSaved: () => void }) {
  const found = cfg.accounts.find((a) => a.id === d.account.id)?.override;
  const [on, setOn] = useState(!!found && Object.values(found.rules).some((v) => v !== null));
  const [rules, setRules] = useState<RuleText>(() => {
    const t = ruleText(cfg.default.rules);
    for (const k of Object.keys(t) as (keyof RuleText)[]) if (found && found.rules[k] !== null) t[k] = String(found.rules[k]);
    return t;
  });
  const limit = found?.limit_bytes ?? null;
  const [limitText, setLimit] = useState(limit === null ? "" : String(+(limit / GIB).toFixed(3)));
  const parsed = parseRules(rules);
  const limitBytes = limitText.trim() === "" ? null : Math.round(Number(limitText) * GIB);
  const limitOk = limitBytes === null || (limitBytes >= cfg.bounds.min_limit_bytes && limitBytes <= cfg.bounds.max_limit_bytes);
  const empty = { keep_last: null, keep_hourly: null, keep_daily: null, keep_weekly: null, keep_monthly: null, keep_yearly: null };
  const entry = typeof parsed !== "string" && limitOk ? { ...(on ? parsed : empty), limit_bytes: limitBytes } : null;
  const overrides = entry ? { [d.account.id]: entry } : {};
  return (
    <div>
      <p class="small">They apply to every profile of this account that has no group of its own, and win over the account's group.</p>
      <label class="bk-check">
        <input type="checkbox" checked={on} onChange={(e) => setOn((e.target as HTMLInputElement).checked)} />
        This account has its own settings
      </label>
      {on && <RuleFields value={rules} onChange={setRules} prefix="own" />}
      <label class="field">
        <span class="lbl">Own storage limit (GB), empty for none</span>
        <input class="input" type="number" min={0} step="any" value={limitText} onInput={(e) => setLimit((e.target as HTMLInputElement).value)} />
      </label>
      {!limitOk && <p class="impact bad">This limit is outside what the server allows.</p>}
      {entry && (
        <Review
          label="Save"
          change={{ kind: "default", overrides }}
          onSave={async (confirm) => {
            await adm().saveRetention({ default: { ...cfg.default.rules, limit_bytes: cfg.default.limit_bytes }, overrides }, confirm);
            toast("Saved.");
            onSaved();
          }}
        />
      )}
    </div>
  );
}
