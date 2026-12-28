// What running the server costs, per account and shared, at Cloudflare's list prices (design section 121).
import { useState } from "preact/hooks";
import { COST_PERIODS, type CostAbout, type CostBrief, type CostChange, type CostDetail, type CostPart, type CostPeriod, type Costs } from "../../adminapi/costs";
import { bytes, localDate } from "../../format";
import { remote, toast, useAsync } from "../../store";
import { ErrorBox, FoldCard, Loading, PageHead, useAction } from "../../ui";
import { StorageBar, type Seg } from "./StorageBar";

const adm = () => remote().admin;

const PERIOD_NAMES: Record<CostPeriod, string> = { month: "This month so far", last30: "Last 30 days", projected: "This month, projected" };
const PARTS: [CostPart, string][] = [["plan", "other"], ["requests", "1"], ["database", "2"], ["files", "3"], ["objects", "4"], ["logs", "5"], ["mail", "6"]];

/** US dollars, small amounts with enough digits to tell them apart. */
export function usd(n: number): string {
  if (n === 0) return "$0";
  if (n < 0.0001) return "under $0.0001";
  return "$" + (n < 0.01 ? n.toPrecision(2) : n.toFixed(2));
}
/** ... and in the administrator's own currency behind it, when a rate is typed in. */
function money(n: number, c: CostAbout["currency"]): string {
  if (!c || n === 0) return usd(n);
  const v = n * c.rate;
  return `${usd(n)} (${v < 0.01 ? "under " + c.code + " 0.01" : c.code + " " + v.toFixed(2)})`;
}
const segs = (about: CostAbout, b: CostBrief): Seg[] => PARTS.map(([part, color]) => ({ key: part, label: about.part_names[part], bytes: b.parts[part] ?? 0, color }));

const count = new Intl.NumberFormat("en-US", { maximumFractionDigits: 0 });
function quantity(unit: string, qty: number): string {
  // Cloudflare's GB is a thousand million bytes, so that the quantity times the price gives the cost
  if (unit === "GB-month" || unit === "GB") return (qty < 1 ? qty.toPrecision(3) : qty.toFixed(2)) + " " + unit;
  if (unit === "month" || unit === "database-month") return String(qty);
  if (unit === "million GB-s") return (qty < 10 ? qty.toPrecision(2) : count.format(qty)) + " GB-s";
  return count.format(Math.round(qty));
}

function Periods({ period, onPick }: { period: CostPeriod; onPick: (p: CostPeriod) => void }) {
  return (
    <div class="periods" role="group" aria-label="Period">
      {COST_PERIODS.map((p) => (
        <button key={p} type="button" class="btn sm" aria-pressed={p === period} onClick={() => onPick(p)}>
          {PERIOD_NAMES[p]}
        </button>
      ))}
    </div>
  );
}

/** A forecast from a few hours of counting says little. */
const rough = (a: CostAbout) => a.now - a.since < 3 * 86_400_000;
const Since = ({ about }: { about: CostAbout }) => (
  <p class="muted small" data-testid="cost-since">
    {rough(about) && <strong>Less than three days are counted so far: the projected month is rough. </strong>}
    Counting since {localDate(about.since)} (days in UTC). Counts and stored sizes are measured; CPU time, Durable Object duration, log volume and each account's share of the database are estimated, so every total is an estimate. No free amounts of the plan are taken off: the bill is lower.
    Counts that a server instance had not written when it stopped are missing.
  </p>
);

export function CostsPage() {
  const q = useAsync(() => adm().costs(), []);
  const [period, setPeriod] = useState<CostPeriod>("last30");
  const [saved, setSaved] = useState<Costs | null>(null);
  const c = saved ?? q.data;
  return (
    <div class="costs">
      <PageHead title="Costs" sub="What this server costs to run at Cloudflare's list prices. One server is one tenant today: these are the tenant's numbers." />
      {q.error && !c && <ErrorBox error={q.error} retry={q.reload} what="Could not work out the costs" />}
      {!c && !q.error && <Loading what="Adding up…" />}
      {c && <Page c={c} period={period} setPeriod={setPeriod} onSaved={setSaved} />}
    </div>
  );
}

function Page({ c, period, setPeriod, onSaved }: { c: Costs; period: CostPeriod; setPeriod: (p: CostPeriod) => void; onSaved: (c: Costs) => void }) {
  const t = c.periods[period];
  const accounts = [...c.accounts].sort((a, b) => b[period].total - a[period].total || a.name.localeCompare(b.name));
  const biggest = Math.max(...accounts.map((a) => a[period].total), 1e-12);
  return (
    <>
      <Periods period={period} onPick={setPeriod} />
      <section class="card pad" data-testid="cost-summary">
        <dl class="figures">
          <div>
            <dt>Total (estimated)</dt>
            <dd data-testid="cost-total">{money(t.total, c.currency)}</dd>
          </div>
          <div>
            <dt>Shared, not of any account</dt>
            <dd data-testid="cost-shared">{money(t.shared.total, c.currency)}</dd>
          </div>
          <div>
            <dt>Average per account ({accounts.length})</dt>
            <dd data-testid="cost-average">{money(t.average, c.currency)}</dd>
          </div>
        </dl>
        <Since about={c} />
        <h3>Shared</h3>
        <StorageBar segs={segs(c, t.shared)} title="Shared costs" fmt={usd} nothing="nothing" />
        <p class="small">
          The plan's fee, the nightly work, sign-in, downloads and administration. <a href="#/admin/costs/shared">Line by line</a>
        </p>
      </section>
      <section class="card pad">
        <h2>Accounts</h2>
        {accounts.length === 0 && <p class="muted">No accounts yet.</p>}
        <ul class="srows" data-testid="cost-accounts">
          {accounts.map((a) => (
            <li key={a.id}>
              <a href={`#/admin/costs/${a.id}`}>
                <span class="name">{a.name}</span>
                <span class="size">{money(a[period].total, c.currency)}</span>
                <StorageBar segs={segs(c, a[period])} title={a.name} small scale={biggest} fmt={usd} nothing="nothing" />
              </a>
            </li>
          ))}
        </ul>
        <ul class="slegend">
          {PARTS.filter(([p]) => p !== "plan" && p !== "mail").map(([p, color]) => (
            <li key={p}>
              <span class={"dot c-" + color} aria-hidden="true" />
              <span>{c.part_names[p]}</span>
            </li>
          ))}
        </ul>
      </section>
      <Estimate c={c} />
      <Prices c={c} onSaved={onSaved} />
      <p class="muted small">
        The counting itself wrote {count.format(c.counting.rows)} database rows in the last 30 days, of {count.format(c.counting.of_rows)} shared rows written (both measured).
      </p>
    </>
  );
}

function Estimate({ c }: { c: Costs }) {
  const [n, setN] = useState(String(Math.max(100, c.accounts.length)));
  const people = Math.max(0, Math.floor(Number(n) || 0));
  const m = c.periods.projected;
  const like = (each: number) => money(m.shared.total + people * each, c.currency) + " a month";
  return (
    <section class="card pad" data-testid="cost-estimate">
      <h2>Estimate</h2>
      <div class="fields">
        <label>
          Number of accounts
          <input class="input" type="number" min="0" max="1000000" value={n} onInput={(e) => setN(e.currentTarget.value)} />
        </label>
      </div>
      <dl class="figures">
        <div>
          <dt>If each is like the average</dt>
          <dd data-testid="estimate-average">{like(m.average)}</dd>
        </div>
        <div>
          <dt>If each is like the heaviest tenth</dt>
          <dd data-testid="estimate-heaviest">{like(m.heaviest_tenth)}</dd>
        </div>
      </dl>
      <p class="muted small">
        {rough(c) && "Rough: less than three days are counted. "}Estimated from this month's projection: the shared part ({usd(m.shared.total)}) once, plus {people} times {usd(m.average)} or {usd(m.heaviest_tenth)}.
      </p>
    </section>
  );
}

function Prices({ c, onSaved }: { c: Costs; onSaved: (c: Costs) => void }) {
  const [prices, setPrices] = useState<Record<string, string>>({});
  const [assumed, setAssumed] = useState<Record<string, string>>({});
  const [code, setCode] = useState(c.currency?.code ?? "");
  const [rate, setRate] = useState(c.currency ? String(c.currency.rate) : "");
  const act = useAction();
  const send = async (change: CostChange) => {
    const r = await act.run(() => adm().setPrices(change));
    if (!r) return;
    setPrices({});
    setAssumed({});
    setCode(r.currency?.code ?? "");
    setRate(r.currency ? String(r.currency.rate) : "");
    onSaved(r);
    toast("Saved");
  };
  const number = (text: string) => (text.trim() === "" ? null : Number(text.replace(",", ".")));
  const save = (e: Event) => {
    e.preventDefault();
    const change: CostChange = {
      prices: Object.fromEntries(Object.entries(prices).map(([k, v]) => [k, number(v)])),
      assumptions: Object.fromEntries(Object.entries(assumed).map(([k, v]) => [k, number(v)])),
    };
    const wanted = code.trim().toUpperCase();
    if (wanted !== (c.currency?.code ?? "") || rate !== (c.currency ? String(c.currency.rate) : "")) change.currency = wanted ? { code: wanted, rate: number(rate) ?? 0 } : null;
    void send(change);
  };
  return (
    <FoldCard id="cost-prices" title="Prices and assumptions" fact={`list prices of ${c.list_date}`}>
      <form onSubmit={save}>
        {act.error && <ErrorBox error={act.error} what="Not saved" />}
        <p class="muted small">US dollars. An empty field keeps what is shown.</p>
        <table class="t stackable" aria-label="Prices">
          <thead>
            <tr>
              <th>What</th>
              <th class="num">Price</th>
              <th>For</th>
              <th class="num">List price</th>
              <th>Source</th>
              <th>
                <span class="sr">Back</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {c.prices.map((p) => (
              <tr key={p.id} data-price={p.id}>
                <td data-label="What">
                  {p.name}
                  {p.note && <div class="muted small">{p.note}</div>}
                </td>
                <td data-label="Price" class="num">
                  <input class="input price-input" inputMode="decimal" aria-label={`Price of ${p.name}`} placeholder={String(p.price)} value={prices[p.id] ?? ""} onInput={(e) => setPrices({ ...prices, [p.id]: e.currentTarget.value })} />
                </td>
                <td data-label="For">{p.unit}</td>
                <td data-label="List price" class="num">
                  ${p.list}
                </td>
                <td data-label="Source">
                  {p.link ? (
                    <a href={p.link} target="_blank" rel="noreferrer">
                      Cloudflare, {c.list_date}
                    </a>
                  ) : (
                    <span class="muted">yours</span>
                  )}
                </td>
                <td>
                  {p.changed && (
                    <button type="button" class="btn sm" disabled={act.busy} onClick={() => void send({ prices: { [p.id]: null } })}>
                      Back to list price
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        <div class="fields">
          {c.assumptions.map((a) => (
            <label key={a.id}>
              {a.name}
              <input class="input price-input" inputMode="decimal" placeholder={String(a.value)} value={assumed[a.id] ?? ""} onInput={(e) => setAssumed({ ...assumed, [a.id]: e.currentTarget.value })} />
              {a.changed && (
                <button type="button" class="btn sm" disabled={act.busy} onClick={() => void send({ assumptions: { [a.id]: null } })}>
                  Back to {a.default}
                </button>
              )}
            </label>
          ))}
          <label>
            Second currency (3 letters)
            <input class="input price-input" maxLength={3} value={code} placeholder="none" onInput={(e) => setCode(e.currentTarget.value)} />
          </label>
          <label>
            Its units for one US dollar
            <input class="input price-input" inputMode="decimal" value={rate} onInput={(e) => setRate(e.currentTarget.value)} />
          </label>
        </div>
        <div class="fields">
          <button type="submit" class="btn primary" disabled={act.busy}>
            Save
          </button>
        </div>
      </form>
    </FoldCard>
  );
}

export function CostDetails({ id }: { id: string }) {
  const q = useAsync(() => adm().costsOf(id), [id]);
  const [period, setPeriod] = useState<CostPeriod>("last30");
  const d = q.data;
  const name = d?.account.name ?? "…";
  return (
    <div class="costs">
      <PageHead title={name} crumbs={[{ label: "Costs", href: "#/admin/costs" }, { label: name }]} sub={id === "shared" ? "What belongs to no account." : "What this account costs."} />
      {q.error && !d && <ErrorBox error={q.error} retry={q.reload} what="Could not work out the costs" />}
      {!d && !q.error && <Loading what="Adding up…" />}
      {d && <Lines d={d} period={period} setPeriod={setPeriod} />}
      {d && id !== "shared" && <ByProfile d={d} />}
    </div>
  );
}

function Lines({ d, period, setPeriod }: { d: CostDetail; period: CostPeriod; setPeriod: (p: CostPeriod) => void }) {
  const t = d.periods[period];
  return (
    <>
      <Periods period={period} onPick={setPeriod} />
      <section class="card pad">
        <dl class="figures">
          <div>
            <dt>Total (estimated)</dt>
            <dd data-testid="cost-total">{money(t.total, d.currency)}</dd>
          </div>
        </dl>
        <StorageBar segs={segs(d, t)} title={d.account.name} fmt={usd} nothing="nothing" />
        <Since about={d} />
      </section>
      <div class="card wide">
        <table class="t stackable" aria-label="Line by line" data-testid="cost-lines">
          <thead>
            <tr>
              <th>What</th>
              <th class="num">How much</th>
              <th>Price</th>
              <th class="num">Cost</th>
              <th>How known</th>
            </tr>
          </thead>
          <tbody>
            {t.lines.map((l) => {
              const p = d.prices.find((x) => x.id === l.id)!;
              return (
                <tr key={l.id} data-line={l.id}>
                  <td data-label="What">{p.name}</td>
                  <td data-label="How much" class="num">
                    {quantity(p.unit, l.qty)}
                  </td>
                  <td data-label="Price" class="small muted">
                    ${p.price} per {p.unit}
                  </td>
                  <td data-label="Cost" class="num">
                    {money(l.usd, d.currency)}
                  </td>
                  <td data-label="How known">{p.how === "fixed" ? "fixed" : period === "projected" ? "estimated (projected)" : p.how}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </>
  );
}

/** Only storage is known per profile: the requests of a computer are not split over its profiles. */
function ByProfile({ d }: { d: CostDetail }) {
  const q = useAsync(() => adm().accountStorage(d.account.id), [d.account.id]);
  const price = d.prices.find((p) => p.id === "r2_storage")!.price;
  const s = q.data;
  if (q.error) return <ErrorBox error={q.error} retry={q.reload} what="Could not load the profiles" />;
  if (!s) return <Loading what="Counting the storage…" />;
  const rows = s.profiles
    .map((p) => ({ ...p, bytes: s.parts.filter((x) => x.profile_id === p.id).reduce((n, x) => n + x.now + x.older + x.freeable, 0) }))
    .sort((a, b) => b.bytes - a.bytes || a.name.localeCompare(b.name));
  return (
    <section class="card pad" data-testid="cost-profiles">
      <h2>File storage by profile</h2>
      <p class="muted small">What is stored now (measured), for one month at the price above. Requests are counted per account, not per profile.</p>
      {rows.length === 0 && <p class="muted">No profiles.</p>}
      <ul class="srows">
        {rows.map((p) => (
          <li key={p.id}>
            <a href={`#/admin/accounts/${d.account.id}/${p.id}`}>
              <span class="name">{p.name}</span>
              <span class="size">
                {bytes(p.bytes)}, {money((p.bytes / 1e9) * price, d.currency)} a month
              </span>
            </a>
          </li>
        ))}
      </ul>
    </section>
  );
}
