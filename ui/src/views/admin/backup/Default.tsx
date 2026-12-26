import { useEffect, useState } from "preact/hooks";
import type { RetentionConfig } from "../../../adminapi/backup";
import { bytes, plural } from "../../../format";
import { toast, useAsync } from "../../../store";
import { Banner, ErrorBox, Loading, PageHead } from "../../../ui";
import { Pending, Review, RuleFields, adm, parseRules, ruleText, type RuleText } from "./shared";
import { GIB } from "./words";

const gib = (n: number) => String(+(n / GIB).toFixed(3));

export function Default() {
  const cfgQ = useAsync(() => adm().retention(), []);
  const [tick, setTick] = useState(0);
  const reload = () => {
    setTick((n) => n + 1);
    cfgQ.reload();
  };
  return (
    <>
      <PageHead title="Backup retention" sub="The default settings: which versions are kept, for everybody without a group or values of their own." />
      <Pending tick={tick} onCancelled={reload} />
      {cfgQ.error && !cfgQ.data && <ErrorBox error={cfgQ.error} retry={cfgQ.reload} what="Could not load the default settings" />}
      {!cfgQ.data && !cfgQ.error && <Loading what="Loading the default settings…" />}
      {cfgQ.data && <Form key={JSON.stringify(cfgQ.data.default)} cfg={cfgQ.data} onSaved={reload} />}
    </>
  );
}

function Form({ cfg, onSaved }: { cfg: RetentionConfig; onSaved: () => void }) {
  const [rules, setRules] = useState<RuleText>(() => ruleText(cfg.default.rules));
  const [limit, setLimit] = useState(() => gib(cfg.default.limit_bytes));
  const [saved, setSaved] = useState(false);
  const parsed = parseRules(rules);
  const limitBytes = Math.round(Number(limit) * GIB);
  const { min_limit_bytes: min, max_limit_bytes: max } = cfg.bounds;
  const limitOk = limit.trim() !== "" && Number.isFinite(limitBytes) && limitBytes >= min && limitBytes <= max;
  const draft = typeof parsed !== "string" && limitOk ? { ...parsed, limit_bytes: limitBytes } : null;
  const dirty = JSON.stringify(rules) !== JSON.stringify(ruleText(cfg.default.rules)) || limit !== gib(cfg.default.limit_bytes);
  const own = cfg.accounts.filter((a) => a.override.limit_bytes !== null || Object.values(a.override.rules).some((v) => v !== null)).length;
  useEffect(() => {
    if (dirty) setSaved(false);
  }, [rules, limit]);

  return (
    <section class="card pad" aria-label="Default settings" data-testid="ret-default">
      {!cfg.stored && (
        <Banner level="info" title="Nothing saved yet">
          These are the built-in settings. They apply until you save others.
        </Banner>
      )}
      <RuleFields value={rules} onChange={setRules} prefix="ret-def" />
      <label class="field bk-narrow">
        <span class="lbl">Storage limit for each account (GiB)</span>
        <input class="input" type="number" min={0} step="any" data-testid="ret-def-limit" value={limit} onInput={(e) => setLimit((e.target as HTMLInputElement).value)} />
      </label>
      {!limitOk && (
        <p class="impact bad" role="alert">
          Enter a limit from {bytes(min)} to {bytes(max)}.
        </p>
      )}
      <p class="muted small">An account over its limit also loses its oldest versions.</p>
      {own > 0 && (
        <p class="small">
          {plural(own, "account")} {own === 1 ? "has" : "have"} values of their own, which win over these. <a href="#/admin/backup/profiles?group=own">Show their profiles</a>
        </p>
      )}
      {draft && dirty ? (
        <Review
          testid="ret-review"
          label="Save the default settings"
          change={{ kind: "default", default: draft }}
          onSave={async (confirm) => {
            await adm().saveRetention({ default: draft, overrides: {} }, confirm);
            toast("Default settings saved.");
            setSaved(true);
            onSaved();
          }}
        />
      ) : (
        <p class="muted small" role="status">
          {saved ? "Saved." : "Change a number to see what it would delete and to save it."}
        </p>
      )}
    </section>
  );
}
