// Random histories against the plan. Tests named F.. fail on 08b3ba1.
import { describe, expect, it } from "vitest";
import { RULE_KEYS, planAccount, selectKeep, type ModelEvent, type ModelSnap, type Rules } from "../../src/retention";
import { planOne, planned } from "../../src/prune";
import { compare, rulesShrink, type Settings } from "../../src/retentionSettings";
import { effective } from "../old012/retentionConfig";
import * as old from "../old012/retention";
let seed = 7;
const rnd = () => { // mulberry32
  seed = (seed + 0x6d2b79f5) | 0;
  let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
  t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
  return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
};
const int = (n: number) => Math.floor(rnd() * n);
const DAY = 86_400_000, T0 = Date.UTC(2026, 9, 1);
const hist = (n: number, span: number) => Array.from({ length: n }, () => T0 + Math.floor(rnd() * span * DAY)).sort((a, b) => a - b).map((t, i) => ({ id: String(i).padStart(4, "0"), created_at: t }));
const R = (f: () => number) => Object.fromEntries(RULE_KEYS.map((k) => [k, f()])) as Rules;
function model(n: number, profiles: number) {
  const snaps: ModelSnap[] = [], events: ModelEvent[] = [];
  const last = new Map<string, string>();
  hist(n, 200).forEach((s) => {
    const p = "p" + int(profiles);
    snaps.push({ ...s, profile_id: p, layer: "common", ref_parent: last.get(p) ?? null, ref_base: last.has(p) ? 0 : 1, manifest_blob: "m" + s.id, manifest_size: 10, head: false, pinned: rnd() < 0.03 });
    events.push({ snapshot_id: s.id, blob_id: "b" + s.id, dead: 0, size: 1000 });
    if (last.has(p) && rnd() < 0.7) events.push({ snapshot_id: s.id, blob_id: "b" + last.get(p), dead: 1, size: 0 });
    last.set(p, s.id);
  });
  for (const id of last.values()) snaps.find((s) => s.id === id)!.head = true;
  return { snaps, events, used_bytes: n * 1010 };
}
describe("without groups", () => {
  it("whatever the rows hold, the new plan deletes nothing the old one kept", () => {
    const odd: unknown[] = [0, 1, 2, 5, -1, -1000, 2.5, 1000, 1001, 1e12, 2 ** 60, "3", "x", "", null, NaN, Infinity];
    let same = 0, safer = 0;
    for (let i = 0; i < 6000; i++) {
      const d = model(5 + int(40), 3);
      const plain = i % 2 === 0;
      const v = () => (plain ? int(6) : odd[int(odd.length)]);
      const def = rnd() < 0.8 ? { rules: R(v as any), limit: rnd() < 0.5 ? null : plain ? int(40000) : v() } : null;
      const own = rnd() < 0.6 ? R((() => (rnd() < 0.5 ? null : v())) as any) : null;
      const quota = rnd() < 0.4 ? (plain ? int(40000) : v()) : null;
      const s: Settings = { def: def as any, groups: new Map(), profiles: new Map(), accounts: new Map([["a", { group: null, quota: quota as any, own: own as any, hold_until: null }]]) };
      const neu = planned(planOne(d, s, "a", false));
      const pol = effective({ rules: (def?.rules ?? old.BUILTIN_RULES) as any, limit_bytes: (def?.limit ?? old.BUILTIN_LIMIT_BYTES) as any }, own as any, quota as any);
      const o = old.planAccount(d.snaps as any, d.events as any, pol.rules, pol.limit_bytes, d.used_bytes);
      const was = [...o.retentionRemove, ...o.limitRemove];
      if (plain) expect(neu).toEqual(was);
      else {
        const w = new Set(was);
        const more = neu.filter((x) => !w.has(x));
        if (more.length) throw new Error(JSON.stringify({ def, own, quota, more: more.length, was: was.length }));
        if (neu.length === was.length) same++; else safer++;
      }
    }
    console.log("damaged rows: same", same, "keeps more", safer);
  }, 60_000);
});
describe("a run cut off anywhere", () => {
  it("the later runs together delete exactly what one run would have (rules), and never a head, a reported base or the newest", () => {
    for (let i = 0; i < 3000; i++) {
      const d = model(5 + int(50), 3);
      const per = [R(() => int(5)), R(() => int(5)), R(() => 0)];
      const rules = (p: string) => per[Number(p[1])]!;
      const lim = rnd() < 0.5 ? null : int(50000);
      const whole = planAccount(d.snaps, d.events, rules, lim, d.used_bytes);
      const cut = new Set(planned(whole).slice(0, 1 + int(10)));
      for (const s of d.snaps) if (s.head || s.pinned) expect(planned(whole)).not.toContain(s.id);
      if (lim !== null) continue;
      const rest = d.snaps.filter((s) => !cut.has(s.id));
      const again = planAccount(rest, [], rules, null, 0);
      expect([...cut, ...again.retentionRemove].sort()).toEqual([...whole.retentionRemove].sort());
    }
  }, 60_000);
});
describe("a change that lowers no number", () => {
  // The keep rules cannot be made monotone (ISO weeks cross months), so the answer to F12 is the wait: every change
  // that can delete more after a later commit is marked by compare(), and saveChange then holds the old rules for a day.
  it("F12: deletes nothing now but more after one more commit: compare() marks every such change, so it waits", () => {
    let asked = 0, quiet = 0, later = 0; let ex = "";
    for (let i = 0; i < 20000; i++) {
      const h = hist(4 + int(20), 120);
      const a = R(() => (rnd() < 0.5 ? 0 : 1 + int(4)));
      const b = { ...a }; for (const k of RULE_KEYS) if (rnd() < 0.4) b[k] += 1 + int(6);
      if (!RULE_KEYS.some((k) => a[k]) || rulesShrink(a, b)) continue;
      const settled = h.filter((s) => selectKeep(h, a).has(s.id));
      const kb = selectKeep(settled, b);
      if (settled.some((s) => !kb.has(s.id))) { asked++; continue; }
      quiet++;
      const next = [...settled, { id: "9999", created_at: Math.max(T0 + 120 * DAY, settled.at(-1)!.created_at) + int(2 * DAY) }];
      const ka = selectKeep(next, a), kb2 = selectKeep(next, b);
      const lost = next.filter((s) => ka.has(s.id) && !kb2.has(s.id));
      const st = (r: Rules): Settings => ({ def: { rules: r, limit: null }, groups: new Map(), profiles: new Map(), accounts: new Map([["a", { group: null, quota: null, own: null, hold_until: null }]]) });
      if (lost.length && !compare(st(a), st(b)).later) { later++; ex ||= JSON.stringify({ a, b, days: next.map((s) => new Date(s.created_at).toISOString().slice(0, 16)), lost: lost.map((s) => new Date(s.created_at).toISOString().slice(0, 16)) }); }
    }
    console.log("F12 asked", asked, "not asked", quiet, "of these delete more after one commit", later, ex);
    expect(later).toBe(0);
  }, 120_000);
});
