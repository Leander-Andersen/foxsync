import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { bytes, plural } from "../../../format";
import { remote, toast, useAsync } from "../../../store";
import { RULE_KEYS } from "../../../adminapi/backup";
import type { CleanupResult, RetentionConfig, RetentionDraft, RetentionPreview, RetentionPreviewAccount, RuleKey } from "../../../adminapi/backup";
import { Banner, ConfirmDialog, Empty, ErrorBox, Loading, PageHead, Pill, Spinner } from "../../../ui";

const adm = () => remote().admin;
const GIB = 1024 ** 3;

/** Names and one-line meaning of each rule, as in Proxmox Backup Server. */
const RULES: Record<RuleKey, [string, string]> = {
  keep_last: ["Keep last", "the newest N snapshots"],
  keep_hourly: ["Keep hourly", "the newest snapshot of each of the last N hours"],
  keep_daily: ["Keep daily", "the newest snapshot of each of the last N days"],
  keep_weekly: ["Keep weekly", "the newest snapshot of each of the last N weeks (ISO weeks)"],
  keep_monthly: ["Keep monthly", "the newest snapshot of each of the last N months"],
  keep_yearly: ["Keep yearly", "the newest snapshot of each of the last N years"],
};

interface Form {
  def: Record<RuleKey, string>;
  limit: string; // GiB
  ov: Record<string, { on: boolean; rules: Record<RuleKey, string>; limit: string }>;
}

const gib = (n: number) => String(+(n / GIB).toFixed(3));

function formOf(c: RetentionConfig): Form {
  const def = Object.fromEntries(RULE_KEYS.map((k) => [k, String(c.default.rules[k])])) as Form["def"];
  const ov: Form["ov"] = {};
  for (const a of c.accounts) {
    const o = a.override;
    const on = RULE_KEYS.some((k) => o.rules[k] !== null) || o.limit_bytes !== null;
    ov[a.id] = {
      on,
      rules: Object.fromEntries(RULE_KEYS.map((k) => [k, o.rules[k] === null ? "" : String(o.rules[k])])) as Form["def"],
      limit: o.limit_bytes === null ? "" : gib(o.limit_bytes),
    };
  }
  return { def, limit: gib(c.default.limit_bytes), ov };
}

const intOf = (s: string, max: number): number | null | "bad" => {
  if (s.trim() === "") return null;
  const n = Number(s);
  return Number.isInteger(n) && n >= 0 && n <= max ? n : "bad";
};
const limitOf = (s: string, min: number, max: number): number | null | "bad" => {
  if (s.trim() === "") return null;
  const n = Math.round(Number(s) * GIB);
  return Number.isFinite(n) && n >= min && n <= max ? n : "bad";
};

/** The request body for preview and save, or a message about the first invalid field. */
function draftOf(f: Form, c: RetentionConfig): RetentionDraft | string {
  const { max_rule, min_limit_bytes, max_limit_bytes } = c.bounds;
  const def: Record<string, number> = {};
  for (const k of RULE_KEYS) {
    const v = intOf(f.def[k], max_rule);
    if (v === null || v === "bad") return `${RULES[k][0]} must be a whole number from 0 to ${max_rule} (0 = off).`;
    def[k] = v;
  }
  const lim = limitOf(f.limit, min_limit_bytes, max_limit_bytes);
  if (lim === null || lim === "bad") return `The default storage limit must be between ${bytes(min_limit_bytes)} and ${bytes(max_limit_bytes)}.`;
  const overrides: RetentionDraft["overrides"] = {};
  for (const a of c.accounts) {
    const o = f.ov[a.id];
    if (!o) continue;
    const entry: RetentionDraft["overrides"][string] = {};
    if (o.on) {
      for (const k of RULE_KEYS) {
        const v = intOf(o.rules[k], max_rule);
        if (v === "bad") return `${a.name}: ${RULES[k][0]} must be a whole number from 0 to ${max_rule}, or empty to inherit.`;
        entry[k] = v;
      }
      const l = limitOf(o.limit, min_limit_bytes, max_limit_bytes);
      if (l === "bad") return `${a.name}: the storage limit must be between ${bytes(min_limit_bytes)} and ${bytes(max_limit_bytes)}, or empty to inherit.`;
      entry.limit_bytes = l;
    }
    overrides[a.id] = entry;
  }
  return { default: { ...(def as RetentionDraft["default"]), limit_bytes: lim }, overrides };
}

export function Default() {
  const cfgQ = useAsync(() => adm().retention(), []);
  const cfg = cfgQ.data;
  const [form, setForm] = useState<Form | null>(null);
  const [base, setBase] = useState("");
  const [pv, setPv] = useState<RetentionPreview | null>(null);
  const [pvErr, setPvErr] = useState<Error | null>(null);
  const [pvBusy, setPvBusy] = useState(false);
  const [confirm, setConfirm] = useState<null | { snapshots: number; freed: number; accounts: number }>(null);
  const [clean, setClean] = useState<null | { id: string; name: string }>(null);
  const [saving, setSaving] = useState(false);
  const [saveErr, setSaveErr] = useState<Error | null>(null);
  const seq = useRef(0);
  const [bump, setBump] = useState(0);

  // a freshly loaded configuration resets the form (first load, after a save, after a cleanup)
  useEffect(() => {
    if (!cfg) return;
    const f = formOf(cfg);
    setForm(f);
    const d = draftOf(f, cfg);
    setBase(typeof d === "string" ? "" : JSON.stringify(d));
  }, [cfg]);

  const draft = useMemo(() => (cfg && form ? draftOf(form, cfg) : null), [cfg, form]);
  const key = typeof draft === "string" || draft === null ? null : JSON.stringify(draft);
  const dirty = key !== null && key !== base;

  // live preview, debounced: nothing is written by it
  useEffect(() => {
    if (key === null) return;
    const my = ++seq.current;
    setPvBusy(true);
    const t = setTimeout(() => {
      adm()
        .previewRetention(JSON.parse(key) as RetentionDraft)
        .then(
          (r) => my === seq.current && (setPv(r), setPvErr(null), setPvBusy(false)),
          (e) => my === seq.current && (setPvErr(e as Error), setPvBusy(false)),
        );
    }, 400);
    return () => clearTimeout(t);
  }, [key, bump]);

  if (cfgQ.error && !cfg) return <ErrorBox error={cfgQ.error} retry={cfgQ.reload} what="Could not load the retention settings" />;
  if (!cfg || !form) return <Loading what="Loading retention settings…" />;

  const set = (patch: Partial<Form>) => setForm({ ...form, ...patch });
  const setOv = (id: string, patch: Partial<Form["ov"][string]>) => setForm({ ...form, ov: { ...form.ov, [id]: { ...form.ov[id]!, ...patch } } });
  const byId = new Map((pv?.accounts ?? []).map((a) => [a.account_id, a]));

  const askSave = async () => {
    if (typeof draft === "string" || draft === null) return;
    setSaveErr(null);
    setSaving(true);
    try {
      const r = await adm().previewRetention(draft); // fresh numbers for the confirmation
      setConfirm({ snapshots: r.totals.snapshots_removed, freed: r.totals.freed_bytes, accounts: r.accounts.filter((a) => a.snapshots_after < a.snapshots_now).length });
    } catch (e) {
      setSaveErr(e as Error);
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      <PageHead title="Backup retention" sub="Which snapshots each account keeps, and how much it may store. Applied by the nightly cleanup; heads and the newest snapshot are never removed.">
        <button class="btn primary" data-testid="ret-save" disabled={!dirty || saving || typeof draft === "string"} onClick={askSave}>
          {saving && <Spinner label="Checking" />} Save changes
        </button>
      </PageHead>

      {typeof draft === "string" && (
        <Banner level="warn" title="Check the values">
          <span data-testid="ret-invalid">{draft}</span>
        </Banner>
      )}
      {saveErr && <ErrorBox error={saveErr} what="Could not save" />}
      {!cfg.stored && (
        <Banner level="info" title="Nothing saved yet">
          These are the built-in defaults. They apply until you save.
        </Banner>
      )}

      <section class="block" aria-label="Environment default">
        <header>
          <h2>Default for every account</h2>
          <span class="sub">Like Proxmox Backup Server prune options, applied per profile and layer. 0 switches a rule off; all off keeps everything.</span>
        </header>
        <div class="card pad" data-testid="ret-default">
          <div class="ruleform">
            {RULE_KEYS.map((k) => (
              <label class="field" key={k}>
                <span class="lbl">{RULES[k][0]}</span>
                <input class="input compact" type="number" min={0} max={cfg.bounds.max_rule} step={1} data-testid={`ret-def-${k}`} value={form.def[k]} onInput={(e) => set({ def: { ...form.def, [k]: (e.target as HTMLInputElement).value } })} />
                <span class="hint">{RULES[k][1]}</span>
              </label>
            ))}
            <label class="field">
              <span class="lbl">Storage limit (GiB)</span>
              <input class="input compact" type="number" min={0} step="any" data-testid="ret-def-limit" value={form.limit} onInput={(e) => set({ limit: (e.target as HTMLInputElement).value })} />
              <span class="hint">When an account is over it after the rules ran, its oldest history is removed too.</span>
            </label>
          </div>
        </div>
      </section>

      <section class="block" aria-label="Accounts">
        <header>
          <h2>Accounts</h2>
          <span class="sub">
            {pvBusy ? <><Spinner label="Updating the preview" /> Updating preview…</> : pv ? `Preview: ${plural(pv.totals.snapshots_removed, "snapshot")} would be removed, freeing ${bytes(pv.totals.freed_bytes)}` : ""}
          </span>
        </header>
        {pvErr && <ErrorBox error={pvErr} what="Could not compute the preview" />}
        {cfg.accounts.length === 0 && <Empty title="No accounts yet" />}
        <div class="stack">
          {cfg.accounts.map((a) => {
            const o = form.ov[a.id]!;
            const p = byId.get(a.id);
            return (
              <div class="card pad" key={a.id} data-testid="ret-account" data-account={a.id}>
                <div class="row" style="justify-content:space-between">
                  <div class="row">
                    <strong>{a.name}</strong>
                    <Pill level={o.on ? "info" : "neutral"}>{o.on ? "Override" : "Inherits the default"}</Pill>
                  </div>
                  <div class="row">
                    <label>
                      <input type="checkbox" data-testid={`ret-override-${a.id}`} checked={o.on} onChange={(e) => setOv(a.id, { on: (e.target as HTMLInputElement).checked })} /> Override for this account
                    </label>
                    <button class="btn sm danger" data-testid={`ret-cleanup-${a.id}`} onClick={() => setClean({ id: a.id, name: a.name })}>
                      Run cleanup now
                    </button>
                  </div>
                </div>
                {o.on && (
                  <div class="ruleform" style="margin-top:var(--s3)">
                    {RULE_KEYS.map((k) => (
                      <label class="field" key={k}>
                        <span class="lbl">{RULES[k][0]}</span>
                        <input class="input compact" type="number" min={0} max={cfg.bounds.max_rule} step={1} placeholder={`${form.def[k]}`} title={`Default ${form.def[k]}`} data-testid={`ret-${a.id}-${k}`} value={o.rules[k]} onInput={(e) => setOv(a.id, { rules: { ...o.rules, [k]: (e.target as HTMLInputElement).value } })} />
                        <span class="hint">Default {form.def[k]}</span>
                      </label>
                    ))}
                    <label class="field">
                      <span class="lbl">Storage limit (GiB)</span>
                      <input class="input compact" type="number" min={0} step="any" placeholder={`${form.limit}`} title={`Default ${form.limit}`} data-testid={`ret-${a.id}-limit`} value={o.limit} onInput={(e) => setOv(a.id, { limit: (e.target as HTMLInputElement).value })} />
                      <span class="hint">Default {form.limit}</span>
                    </label>
                    <div class="hint full">An empty field inherits the default.</div>
                  </div>
                )}
                {p ? <UsageBar p={p} /> : <p class="muted small" style="margin-top:12px">{pvBusy ? "Calculating…" : "No preview yet."}</p>}
              </div>
            );
          })}
        </div>
      </section>

      {confirm && (
        <ConfirmDialog
          title="Save backup retention?"
          confirmLabel="Save"
          onClose={() => setConfirm(null)}
          onConfirm={async () => {
            await adm().saveRetention(draft as RetentionDraft);
            toast("Backup retention saved.");
            cfgQ.reload();
          }}
        >
          <p data-testid="ret-confirm-text">
            The next nightly run will remove <strong>{plural(confirm.snapshots, "snapshot")}</strong> ({bytes(confirm.freed)} freed) across {plural(confirm.accounts, "account")}.
          </p>
          <p class="muted small">Removed snapshots cannot be restored. Heads and the newest snapshot of every profile layer stay.</p>
        </ConfirmDialog>
      )}

      {clean && (
        <ConfirmDialog
          title={`Run cleanup now for ${clean.name}?`}
          confirmLabel="Run cleanup"
          danger
          onClose={() => setClean(null)}
          onConfirm={async () => {
            const r: CleanupResult = await adm().cleanup(clean.id);
            toast(`Cleanup done: ${plural(r.snapshots_removed, "snapshot")} removed, ${bytes(r.bytes_before - r.bytes_after)} freed.`);
            cfgQ.reload();
            setBump((n) => n + 1);
          }}
        >
          <p>
            This prunes the account's snapshots and deletes unreferenced data right now, using the <strong>saved</strong> settings. It cannot be undone.
          </p>
          {dirty && <Banner level="warn" title="You have unsaved changes">They are not used by the cleanup. Save first to include them.</Banner>}
        </ConfirmDialog>
      )}
    </>
  );
}

/** Stacked bar: current data (heads) | history kept | would be freed (hatched), with the limit as a marker, plus the same numbers as text. */
function UsageBar({ p }: { p: RetentionPreviewAccount }) {
  const scale = Math.max(p.used_bytes, p.limit_bytes, 1) * 1.04;
  const heads = Math.min(p.head_bytes, p.projected_bytes);
  const history = Math.max(0, p.projected_bytes - heads);
  const freed = Math.max(0, p.used_bytes - p.projected_bytes);
  const pct = (n: number) => `${((n / scale) * 100).toFixed(2)}%`;
  const over = p.projected_bytes > p.limit_bytes;
  const summary =
    `Current data ${bytes(heads)}, history kept ${bytes(history)}, would be freed ${bytes(freed)}, limit ${bytes(p.limit_bytes)}, used now ${bytes(p.used_bytes)}.`;
  return (
    <div style="margin-top:var(--s4)" data-testid="ret-preview">
      <div class="retbar" role="img" aria-label={summary}>
        <span class="seg heads" style={`width:${pct(heads)}`} />
        <span class="seg history" style={`width:${pct(history)}`} />
        <span class="seg freed" style={`width:${pct(freed)}`} />
        <span class="limit" style={`left:${pct(p.limit_bytes)}`} title={`Limit ${bytes(p.limit_bytes)}`} />
      </div>
      <ul class="retlegend small">
        <li><span class="sw heads" aria-hidden="true" /> <span class="what">Current data</span> <span class="val"><strong data-testid="ret-heads">{bytes(heads)}</strong></span></li>
        <li><span class="sw history" aria-hidden="true" /> <span class="what">History kept</span> <span class="val"><strong data-testid="ret-history">{bytes(history)}</strong></span></li>
        <li><span class="sw freed" aria-hidden="true" /> <span class="what">Would be freed</span> <span class="val"><strong data-testid="ret-freed">{bytes(freed)}</strong> ({plural(p.snapshots_now - p.snapshots_after, "snapshot")} of {p.snapshots_now})</span></li>
        <li><span class="sw limit" aria-hidden="true" /> <span class="what">Limit</span> <span class="val"><strong>{bytes(p.limit_bytes)}</strong>, used now {bytes(p.used_bytes)}</span></li>
      </ul>
      {over && <Pill level="bad" title="Heads alone are over the limit">Still over the limit after cleanup</Pill>}
      <p class="small" style="margin-top:var(--s2)" data-testid="ret-full-by">
        {p.full_by ? `At ~${bytes(p.growth_bytes_per_day)}/day this account is full by ${p.full_by}.` : "Not expected to fill up."}
      </p>
    </div>
  );
}
