// Backup groups (DESIGN section 97), the pure part. The first block is the promise that matters most: while no group
// exists, the nightly run deletes exactly what it deleted before. oldretention.ts is the rule as it was.
import { describe, expect, it } from "vitest";
import { BUILTIN_LIMIT_BYTES, BUILTIN_RULES, RULE_KEYS, planAccount, type ModelEvent, type ModelSnap, type Rules } from "../../src/retention";
import { ALL_OFF, apply, compare, diff, limitFor, revert, rulesFor, unreadable, type AccountSettings, type GroupRow, type Settings } from "../../src/retentionSettings";
import * as Old from "./oldretention";

/** A small seeded generator, so that a failure names the history that caused it. */
function rng(seed: number) {
  let a = seed >>> 0;
  const next = () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
  return { next, int: (n: number) => Math.floor(next() * n), pick: <T>(l: T[]) => l[Math.floor(next() * l.length)]! };
}
type R = ReturnType<typeof rng>;

const HOUR = 3_600_000;
const NOW = Date.UTC(2026, 11, 26);

function history(r: R): { snaps: ModelSnap[]; events: ModelEvent[]; used: number } {
  const snaps: ModelSnap[] = [];
  const events: ModelEvent[] = [];
  const size = new Map<string, number>();
  let n = 0;
  const profiles = 1 + r.int(4);
  for (let p = 0; p < profiles; p++) {
    for (const layer of r.next() < 0.5 ? ["common"] : ["common", "firefox"]) {
      let t = NOW - (1 + r.int(900)) * 24 * HOUR;
      let prev: string | null = null;
      const count = r.int(50);
      for (let i = 0; i < count; i++) {
        t += r.pick([1, 60_000, HOUR / 2, HOUR, 7 * HOUR, 24 * HOUR, 8 * 24 * HOUR, 40 * 24 * HOUR]);
        const id = `s${String(n++).padStart(5, "0")}`;
        const base = !prev || r.next() < 0.1;
        snaps.push({ id, profile_id: `p${p}`, layer, created_at: t, ref_parent: base ? null : prev, ref_base: base ? 1 : 0, manifest_blob: "m" + id, manifest_size: 1 + r.int(100), head: false, pinned: r.next() < 0.05 });
        for (let b = 0; b < 1 + r.int(3); b++) {
          const blob = `b${p}-${r.int(30)}`;
          if (!size.has(blob)) size.set(blob, 1 + r.int(5000));
          const dead = !base && r.next() < 0.3 ? 1 : 0;
          events.push({ snapshot_id: id, blob_id: blob, dead, size: dead ? 0 : size.get(blob)! });
        }
        prev = id;
      }
      const mine = snaps.filter((s) => s.profile_id === `p${p}` && s.layer === layer);
      // usually the newest, after a rollback an older one
      if (mine.length) (r.next() < 0.8 ? mine[mine.length - 1]! : r.pick(mine)).head = true;
    }
  }
  return { snaps, events, used: r.int(400_000) };
}

const ruleValue = (r: R) => r.pick([0, 0, 0, 1, 2, 3, 5, 10, 24, 1000]);
const randomRules = (r: R): Rules => (r.next() < 0.1 ? { ...ALL_OFF } : (Object.fromEntries(RULE_KEYS.map((k) => [k, ruleValue(r)])) as Rules));

/** Settings without any group, as 0.12 could hold them. */
function plainSettings(r: R): Settings {
  const own = r.next() < 0.5 ? (Object.fromEntries(RULE_KEYS.map((k) => [k, r.next() < 0.5 ? null : ruleValue(r)])) as AccountSettings["own"]) : null;
  return {
    def: r.next() < 0.3 ? null : { rules: randomRules(r), limit: r.next() < 0.2 ? null : r.int(300_000) },
    groups: new Map(),
    accounts: new Map([["A", { group: null, quota: r.next() < 0.6 ? null : r.int(300_000), own, hold_until: null }]]),
    profiles: new Map(),
  };
}

/** What 0.12 did with the same stored values (its loadDefaults and effective, then planAccount). */
function oldPlan(s: Settings, h: ReturnType<typeof history>) {
  const a = s.accounts.get("A")!;
  const rules = { ...((s.def?.rules as Rules) ?? BUILTIN_RULES) } as Rules;
  for (const k of RULE_KEYS) if (typeof a.own?.[k] === "number") rules[k] = a.own[k] as number;
  const limit = (a.quota as number | null) ?? (s.def?.limit as number | null | undefined) ?? BUILTIN_LIMIT_BYTES;
  return Old.planAccount(h.snaps, h.events, rules, limit, h.used);
}

/** What planOne (prune.ts) does with them; written out here because prune.ts needs the Worker. */
function newPlan(s: Settings, h: ReturnType<typeof history>) {
  const keepAll = unreadable(s, "A");
  return planAccount(h.snaps, h.events, keepAll ? { ...ALL_OFF } : (p) => rulesFor(s, "A", p).rules, keepAll ? null : limitFor(s, "A").limit, h.used);
}

describe("without groups nothing changes", () => {
  it("deletes exactly the same versions as the old rule, over 4000 random histories and settings", () => {
    let removedByRules = 0;
    let removedByLimit = 0;
    for (let seed = 1; seed <= 4000; seed++) {
      const r = rng(seed);
      const h = history(r);
      const s = plainSettings(r);
      const before = oldPlan(s, h);
      expect(newPlan(s, h), `seed ${seed}`).toEqual(before);
      removedByRules += before.retentionRemove.length;
      removedByLimit += before.limitRemove.length;
    }
    // the histories really exercise both steps
    expect(removedByRules).toBeGreaterThan(10_000);
    expect(removedByLimit).toBeGreaterThan(1000);
  }, 120_000);

  it("a group nobody is in changes nothing either", () => {
    for (let seed = 1; seed <= 500; seed++) {
      const r = rng(seed);
      const h = history(r);
      const s = plainSettings(r);
      s.groups.set("G", { name: "g", rules: { ...ALL_OFF, keep_last: 1 }, limit: 1, updated_at: 1 });
      expect(newPlan(s, h), `seed ${seed}`).toEqual(oldPlan(s, h));
    }
  });

  it("never removes a head, a reported base or the newest version, whatever the groups say", () => {
    for (let seed = 1; seed <= 1500; seed++) {
      const r = rng(seed);
      const h = history(r);
      const s = plainSettings(r);
      s.groups.set("G", { name: "g", rules: { ...ALL_OFF, keep_last: 1 }, limit: r.int(1000), updated_at: 1 });
      s.accounts.get("A")!.group = r.next() < 0.5 ? "G" : null;
      s.profiles.set("p0", { group: "G", account: "A" });
      const p = newPlan(s, h);
      const gone = new Set([...p.retentionRemove, ...p.limitRemove]);
      const newest = new Map<string, ModelSnap>();
      for (const x of h.snaps) {
        const k = x.profile_id + x.layer;
        if (!newest.has(k) || x.created_at >= newest.get(k)!.created_at) newest.set(k, x);
        if (x.head || x.pinned) expect(gone.has(x.id), `seed ${seed} ${x.id}`).toBe(false);
      }
      for (const x of newest.values()) expect(gone.has(x.id), `seed ${seed} newest ${x.id}`).toBe(false);
    }
  });
});

const rules = (x: Partial<Rules>): Rules => ({ ...ALL_OFF, ...x });
const grp = (x: Partial<Rules>, limit: number | null = null): GroupRow => ({ name: "g", rules: rules(x), limit, updated_at: 1 });
const acc = (x: Partial<AccountSettings> = {}): AccountSettings => ({ group: null, quota: null, own: null, hold_until: null, ...x });
const base = (): Settings => ({
  def: { rules: rules({ keep_daily: 14 }), limit: 1000 },
  groups: new Map([["G", grp({ keep_daily: 30 }, 5000)], ["H", grp({ keep_daily: 2 })]]),
  accounts: new Map([["A", acc()], ["B", acc({ group: "G" })]]),
  profiles: new Map(),
});
const ownRules = (x: Partial<Rules>) => Object.fromEntries(RULE_KEYS.map((k) => [k, x[k] ?? null])) as AccountSettings["own"];

describe("which setting wins", () => {
  it("profile's group, own values, account's group, default, built-in", () => {
    const s = base();
    expect(rulesFor(s, "A", "p")).toMatchObject({ source: "default", rules: rules({ keep_daily: 14 }) });
    expect(rulesFor(s, "B", "p")).toMatchObject({ source: "group", group_id: "G", rules: rules({ keep_daily: 30 }) });
    s.accounts.get("B")!.own = ownRules({ keep_daily: 7 });
    expect(rulesFor(s, "B", "p")).toMatchObject({ source: "own", rules: rules({ keep_daily: 7 }) });
    s.profiles.set("p", { group: "H", account: "B" });
    expect(rulesFor(s, "B", "p")).toMatchObject({ source: "profile_group", group_id: "H", rules: rules({ keep_daily: 2 }) });
    expect(rulesFor(s, "B", "other")).toMatchObject({ source: "own" });
    s.def = null;
    expect(rulesFor(s, "A", "x")).toMatchObject({ source: "builtin", rules: BUILTIN_RULES });
  });

  it("the limit: own, group, default, built-in; a profile's group has no say", () => {
    const s = base();
    expect(limitFor(s, "A")).toEqual({ limit: 1000, source: "default" });
    expect(limitFor(s, "B")).toEqual({ limit: 5000, source: "group" });
    s.profiles.set("p", { group: "G", account: "A" });
    expect(limitFor(s, "A")).toEqual({ limit: 1000, source: "default" });
    s.accounts.get("B")!.quota = 7;
    expect(limitFor(s, "B")).toEqual({ limit: 7, source: "own" });
  });
});

describe("a setting that makes no sense keeps everything", () => {
  const damage: [string, (s: Settings) => void][] = [
    ["a negative default rule", (s) => (s.def!.rules.keep_daily = -1)],
    ["a text in the default", (s) => (s.def!.rules.keep_last = "ten")],
    ["a fraction in the default limit", (s) => (s.def!.limit = 1.5)],
    ["a huge own value", (s) => (s.accounts.get("B")!.own = ownRules({ keep_daily: 1e12 }))],
    ["a text as own limit", (s) => (s.accounts.get("B")!.quota = "lots")],
    ["a group that is not there", (s) => (s.accounts.get("B")!.group = "nope")],
    ["a damaged group", (s) => (s.groups.get("G")!.rules.keep_weekly = null)],
    ["a damaged group limit", (s) => (s.groups.get("G")!.limit = -5)],
    ["a profile in a group that is not there", (s) => s.profiles.set("p", { group: "nope", account: "B" })],
  ];
  for (const [what, f] of damage) {
    it(what, () => {
      const s = base();
      f(s);
      expect(unreadable(s, "B")).toBe(true);
    });
  }
});

describe("what deletes more", () => {
  const cmp = (f: (s: Settings) => void, s = base()) => {
    const after: Settings = { def: s.def && { rules: { ...s.def.rules }, limit: s.def.limit }, groups: new Map([...s.groups].map(([k, v]) => [k, { ...v, rules: { ...v.rules } }])), accounts: new Map([...s.accounts].map(([k, v]) => [k, { ...v }])), profiles: new Map(s.profiles) };
    f(after);
    return compare(s, after);
  };
  it("a smaller number, a smaller limit, a first rule where everything was kept", () => {
    expect(cmp((s) => (s.def!.rules.keep_daily = 3))).toEqual({ affected: ["A"], shrinks: true, orphans: true, later: false });
    expect(cmp((s) => (s.def!.limit = 999))).toMatchObject({ affected: ["A"], shrinks: true, orphans: false });
    expect(cmp((s) => (s.def!.rules.keep_daily = 30))).toMatchObject({ affected: ["A"], shrinks: false });
    expect(cmp((s) => (s.def!.rules.keep_daily = 0))).toMatchObject({ shrinks: false });
    const all = base();
    all.def!.rules = { ...ALL_OFF };
    expect(cmp((s) => (s.def!.rules.keep_last = 100), all)).toMatchObject({ shrinks: true });
  });
  it("moving a profile or an account between groups, and leaving one", () => {
    expect(cmp((s) => s.profiles.set("p", { group: "H", account: "A" }))).toMatchObject({ affected: ["A"], shrinks: true });
    expect(cmp((s) => (s.accounts.get("B")!.group = "H"))).toMatchObject({ affected: ["B"], shrinks: true });
    expect(cmp((s) => (s.accounts.get("B")!.group = null))).toMatchObject({ affected: ["B"], shrinks: true });
    expect(cmp((s) => (s.accounts.get("A")!.group = "G"))).toMatchObject({ affected: ["A"], shrinks: false });
  });
  it("deleting a group: keeping its values as their own deletes nothing, the default does", () => {
    const s = base();
    s.accounts.get("B")!.own = ownRules({ keep_last: 3 });
    const keep = apply(s, { kind: "delete_group", id: "G", accounts: "keep_values", profiles: "account" });
    expect(compare(s, keep)).toMatchObject({ shrinks: false, affected: [] });
    expect(compare(s, apply(s, { kind: "delete_group", id: "G", accounts: "default", profiles: "account" }))).toMatchObject({ shrinks: true, affected: ["B"] });
    expect(s.accounts.get("B")!.group).toBe("G");
  });
});

describe("taking a change back", () => {
  it("restores what was there, unless it was changed again", () => {
    const s = base();
    s.profiles.set("p", { group: "G", account: "B" });
    const after = apply(s, { kind: "delete_group", id: "G", accounts: "keep_values", profiles: "H" });
    const entries = diff(s, after);
    const back = revert(after, entries, new Map([["p", "B"]]))!;
    expect(diff(s, back)).toEqual([]);
    const again = apply(after, { kind: "retention", overrides: new Map([["B", { rules: rules({ keep_last: 1 }), limit_bytes: null }]]) });
    expect(revert(again, entries, new Map([["p", "B"]]))).toBeNull();
    // a profile removed meanwhile is left out
    expect(revert(after, entries, new Map())!.profiles.get("p")).toEqual(after.profiles.get("p"));
  });
});

describe("why a larger number can need a confirmation", () => {
  // ISO weeks cross month borders: more weekly versions can cover a month with another version than the monthly rule
  // kept there before. The save therefore asks the stored versions, not only the numbers (backupGroups.deletesMore).
  it("raising keep_weekly can drop a version that keep_monthly kept", () => {
    const at = (d: string) => ({ id: d, created_at: Date.parse(d + "T12:00:00Z") });
    const s = [at("2026-09-02"), at("2026-09-30"), at("2026-10-01")];
    const before = planKeep(s, { keep_monthly: 2 });
    const after = planKeep(s, { keep_weekly: 1, keep_monthly: 2 });
    expect(before).toEqual(["2026-09-30", "2026-10-01"]);
    expect(after).toEqual(["2026-09-02", "2026-10-01"]);
  });
});

function planKeep(s: { id: string; created_at: number }[], r: Partial<Rules>): string[] {
  const snaps = s.map((x) => ({ ...x, profile_id: "p", layer: "common", ref_parent: null, ref_base: 1, manifest_blob: "m" + x.id, manifest_size: 1, head: false }));
  const gone = new Set(planAccount(snaps, [], rules(r), null, 0).retentionRemove);
  return snaps.filter((x) => !gone.has(x.id)).map((x) => x.id);
}
