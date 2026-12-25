import { describe, expect, it } from "vitest";
import {
  BUILTIN_RULES,
  fullBy,
  isoWeekId,
  planAccount,
  selectKeep,
  slopePerDay,
  type ModelEvent,
  type ModelSnap,
  type Rules,
  type SnapInfo,
} from "../../src/retention";

const OFF: Rules = { keep_last: 0, keep_hourly: 0, keep_daily: 0, keep_weekly: 0, keep_monthly: 0, keep_yearly: 0 };
const rules = (r: Partial<Rules>): Rules => ({ ...OFF, ...r });
const at = (s: string) => Date.parse(s + "Z");
const snap = (id: string, when: string, head = false): SnapInfo => ({ id, created_at: at(when), head });
const kept = (snaps: SnapInfo[], r: Partial<Rules>) => [...selectKeep(snaps, rules(r), 0)].sort();

describe("isoWeekId", () => {
  it("uses ISO weeks: the week of the Thursday decides the year", () => {
    expect(isoWeekId(at("2026-01-01T00:00:00"))).toBe("2026-W01"); // Thursday
    expect(isoWeekId(at("2025-12-29T10:00:00"))).toBe("2026-W01"); // Monday of that week
    expect(isoWeekId(at("2026-01-04T23:59:59"))).toBe("2026-W01"); // Sunday
    expect(isoWeekId(at("2025-12-28T12:00:00"))).toBe("2025-W52");
    expect(isoWeekId(at("2021-01-03T12:00:00"))).toBe("2020-W53"); // 2020 has 53 ISO weeks
    expect(isoWeekId(at("2026-12-05T08:00:00"))).toBe("2026-W49");
  });
});

describe("selectKeep (Proxmox Backup Server semantics)", () => {
  const hourly = Array.from({ length: 12 }, (_, i) => snap(`h${String(i).padStart(2, "0")}`, `2026-12-01T${String(i).padStart(2, "0")}:30:00`));

  it("keeps everything when every rule is off", () => {
    expect(kept(hourly, {})).toEqual(hourly.map((s) => s.id).sort());
  });

  it("keep-last keeps the N newest", () => {
    expect(kept(hourly, { keep_last: 3 })).toEqual(["h09", "h10", "h11"]);
  });

  it("keep-hourly keeps the newest snapshot of each of the N newest hours", () => {
    const s = [snap("a", "2026-12-01T10:05:00"), snap("b", "2026-12-01T10:40:00"), snap("c", "2026-12-01T09:50:00"), snap("d", "2026-12-01T07:00:00")];
    expect(kept(s, { keep_hourly: 2 })).toEqual(["b", "c"]);
    expect(kept(s, { keep_hourly: 3 })).toEqual(["b", "c", "d"]);
  });

  it("keep-daily: newest of each day, N days (days without snapshots do not count)", () => {
    const s = [
      snap("d5b", "2026-12-05T18:00:00"),
      snap("d5a", "2026-12-05T06:00:00"),
      snap("d3", "2026-12-03T12:00:00"),
      snap("d2", "2026-12-02T12:00:00"),
      snap("d1", "2026-11-20T12:00:00"),
    ];
    expect(kept(s, { keep_daily: 3 })).toEqual(["d2", "d3", "d5b"]);
  });

  it("a snapshot kept by an earlier rule covers its period for later rules without using up their count", () => {
    const s = [
      snap("d5", "2026-12-05T12:00:00"),
      snap("d4", "2026-12-04T12:00:00"),
      snap("d3", "2026-12-03T12:00:00"),
      snap("d2", "2026-12-02T12:00:00"),
      snap("d1", "2026-12-01T12:00:00"),
    ];
    // keep-last 2 keeps d5 and d4; daily then needs 2 MORE days: d3 and d2
    expect(kept(s, { keep_last: 2, keep_daily: 2 })).toEqual(["d2", "d3", "d4", "d5"]);
    // without keep-last, daily 2 keeps only d5 and d4
    expect(kept(s, { keep_daily: 2 })).toEqual(["d4", "d5"]);
  });

  it("a snapshot an earlier rule discarded stays discarded (PBS marks it Remove)", () => {
    const s = [
      snap("new", "2026-12-05T10:30:00"),
      snap("same-hour", "2026-12-05T10:10:00"), // same hour as "new": hourly discards it
      snap("older", "2026-12-04T09:00:00"),
    ];
    // hourly 1 keeps "new" and discards "same-hour"; daily 2 then keeps "older" (the next uncovered day), never "same-hour"
    expect(kept(s, { keep_hourly: 1, keep_daily: 2 })).toEqual(["new", "older"]);
  });

  it("keep-weekly uses ISO weeks (Monday to Sunday, UTC)", () => {
    const s = [
      snap("sun", "2026-12-06T23:00:00"), // W49
      snap("mon", "2026-11-30T00:10:00"), // W49
      snap("prev-sun", "2026-11-29T23:59:00"), // W48
      snap("prev-mon", "2026-11-23T00:00:00"), // W48
      snap("w47", "2026-11-18T12:00:00"),
    ];
    expect(kept(s, { keep_weekly: 2 })).toEqual(["prev-sun", "sun"]);
  });

  it("keep-monthly and keep-yearly", () => {
    const s = [
      snap("dec", "2026-12-20T00:00:00"),
      snap("dec-early", "2026-12-02T00:00:00"),
      snap("nov", "2026-11-30T23:00:00"),
      snap("oct", "2026-10-01T00:00:00"),
      snap("y25", "2025-06-01T00:00:00"),
      snap("y24", "2024-06-01T00:00:00"),
    ];
    expect(kept(s, { keep_monthly: 2 })).toEqual(["dec", "nov"]);
    expect(kept(s, { keep_yearly: 2 })).toEqual(["dec", "y25"]);
    expect(kept(s, { keep_monthly: 3, keep_yearly: 3 })).toEqual(["dec", "nov", "oct", "y24", "y25"]);
  });

  it("buckets are UTC: a snapshot just before midnight belongs to the earlier day", () => {
    const s = [snap("b", "2026-12-05T00:00:01"), snap("a", "2026-12-04T23:59:59")];
    expect(kept(s, { keep_daily: 2 })).toEqual(["a", "b"]);
    expect(kept(s, { keep_daily: 1 })).toEqual(["b"]);
  });

  it("never prunes a head or the newest snapshot", () => {
    const s = [snap("new", "2026-12-05T12:00:00"), snap("mid", "2026-12-03T12:00:00"), snap("head", "2026-01-01T00:00:00", true), snap("old", "2025-01-01T00:00:00")];
    expect(kept(s, { keep_yearly: 1 })).toEqual(["head", "new"]);
    // newest is kept even when the rules would drop it (keep-hourly 1 keeps it anyway, here via keep-daily 0 + yearly 1 of 2024)
    expect(kept([snap("only", "2020-01-01T00:00:00")], { keep_last: 1 })).toEqual(["only"]);
  });

  it("is order independent and handles equal timestamps with the id as tie-break", () => {
    const a = [snap("a", "2026-12-05T12:00:00"), snap("b", "2026-12-05T12:00:00"), snap("c", "2026-12-04T12:00:00")];
    expect(kept(a, { keep_last: 1 })).toEqual(["b"]);
    expect(kept([...a].reverse(), { keep_last: 1 })).toEqual(["b"]);
  });

  it("the built-in defaults keep a sensible spread for a snapshot every 30 minutes over 90 days", () => {
    const start = at("2026-09-06T00:00:00");
    const s: SnapInfo[] = [];
    for (let t = start; t <= at("2026-12-05T12:00:00"); t += 30 * 60_000) s.push({ id: "s" + t, created_at: t });
    const keep = selectKeep(s, BUILTIN_RULES, 0);
    // 10 last + 24 hourly (the last 10 snapshots cover 5 hours) + 14 daily + 8 weekly + 12 monthly + 2 yearly, all distinct-ish
    expect(keep.size).toBeGreaterThan(40);
    expect(keep.size).toBeLessThan(75);
    expect(keep.has(s[s.length - 1]!.id)).toBe(true);
  });
});

// ------------------------------------------------------------------------------------------------------------
describe("planAccount: limit step and shared chunks", () => {
  const D = 86_400_000;
  const T0 = at("2026-11-01T00:00:00");
  let n = 0;
  /** a chain of snapshots on one layer, each a delta against the previous; `sets` are the full blob sets */
  function chain(profile: string, sets: string[][], size: Record<string, number>, headIdx: number | null = sets.length - 1) {
    const snaps: ModelSnap[] = [];
    const events: ModelEvent[] = [];
    let prev: string[] = [];
    sets.forEach((set, i) => {
      const id = `${profile}-${String(i).padStart(3, "0")}`;
      snaps.push({
        id,
        profile_id: profile,
        layer: "common",
        created_at: T0 + i * D,
        ref_parent: i === 0 ? null : `${profile}-${String(i - 1).padStart(3, "0")}`,
        ref_base: i === 0 ? 1 : 0,
        manifest_blob: `m${++n}`,
        manifest_size: 1,
        head: i === headIdx,
      });
      for (const b of set) if (!prev.includes(b)) events.push({ snapshot_id: id, blob_id: b, dead: 0, size: size[b]! });
      if (i > 0) for (const b of prev) if (!set.includes(b)) events.push({ snapshot_id: id, blob_id: b, dead: 1, size: 0 });
      prev = set;
    });
    return { snaps, events };
  }
  const sz = { a: 100, b: 100, c: 100, d: 100, e: 100 };
  const total = (c: ReturnType<typeof chain>) => {
    const blobs = new Set(c.events.filter((e) => !e.dead).map((e) => e.blob_id));
    return [...blobs].reduce((x, b) => x + (sz as Record<string, number>)[b]!, 0) + c.snaps.length;
  };

  it("counts shared chunks once and frees only chunks no survivor references", () => {
    // s0:{a,b} s1:{b,c} s2:{c,d} s3:{d,e} (head). b is shared by s0,s1; c by s1,s2; d by s2,s3.
    const c = chain("p", [["a", "b"], ["b", "c"], ["c", "d"], ["d", "e"]], sz);
    const used = total(c); // 500 + 4 manifests
    // all rules off: nothing removed by rules; limit 300: must drop the oldest prunable snapshots until under
    const p = planAccount(c.snaps, c.events, OFF, 300, used);
    expect(p.retentionRemove).toEqual([]);
    // dropping s0 frees a (b still held by s1) + manifest = 101; dropping s1 then frees b + manifest = 101 -> 504-202 = 302 > 300;
    // dropping s2 (not the newest, not the head) frees c + manifest = 101 -> 201 <= 300
    expect(p.limitRemove).toEqual(["p-000", "p-001", "p-002"]);
    expect(p.projectedBytes).toBe(used - 303);
    expect(p.snapshotsAfter).toBe(1);
    // the head's set (d, e + its manifest) is what remains
    expect(p.headBytes).toBe(201);
  });

  it("stops as soon as the limit is met and does not double-count a chunk shared by several snapshots", () => {
    const c = chain("p", [["a", "b"], ["a", "b"], ["a", "b"], ["a", "b", "c"]], sz);
    const used = total(c); // a,b,c = 300 + 4 manifests
    // limit 302: dropping snapshots 0 and 1 frees only their manifests (a and b are shared with the head)
    const p = planAccount(c.snaps, c.events, OFF, used - 2, used);
    expect(p.limitRemove).toEqual(["p-000", "p-001"]);
    expect(p.freedByLimit).toBe(2);
    expect(p.projectedBytes).toBe(used - 2);
  });

  it("never touches heads or the newest snapshot of a group, even when the limit cannot be met", () => {
    const c = chain("p", [["a"], ["b"], ["c"], ["d"]], sz, 1); // head is s1, newest is s3
    const used = total(c);
    const p = planAccount(c.snaps, c.events, OFF, 1, used);
    expect(p.limitRemove).toEqual(["p-000", "p-002"]);
    expect(p.snapshotsAfter).toBe(2);
    expect([...p.limitRemove, ...p.retentionRemove]).not.toContain("p-001");
    expect([...p.limitRemove, ...p.retentionRemove]).not.toContain("p-003");
    // heads alone exceed the limit: what is left is the head and the newest
    expect(p.projectedBytes).toBe(used - (100 + 1) * 2);
  });

  it("applies the retention rules per group (profile + layer) before the limit step", () => {
    const x = chain("x", [["a"], ["a"], ["a"], ["a"]], sz);
    const y = chain("y", [["b"], ["b"]], sz);
    const snaps = [...x.snaps, ...y.snaps];
    const events = [...x.events, ...y.events];
    const p = planAccount(snaps, events, rules({ keep_last: 2 }), null, 1000);
    expect(p.retentionRemove).toEqual(["x-000", "x-001"]);
    expect(p.freedByRetention).toBe(2); // two manifests; blob a stays referenced
    expect(p.snapshotsAfter).toBe(4);
    expect(p.limitRemove).toEqual([]);
  });

  it("a blob referenced by a pruned snapshot and a head stays", () => {
    const c = chain("p", [["a", "b"], ["a", "c"]], sz);
    const p = planAccount(c.snaps, c.events, rules({ keep_last: 1 }), null, 1000);
    expect(p.retentionRemove).toEqual(["p-000"]);
    expect(p.freedByRetention).toBe(100 + 1); // b and the manifest; a is shared with the head
  });

  it("walks a long chain without recursion limits", () => {
    const sets = Array.from({ length: 6000 }, (_, i) => ["a", i % 2 ? "b" : "c"]);
    const c = chain("p", sets, sz);
    const p = planAccount(c.snaps, c.events, rules({ keep_last: 5 }), null, 100_000);
    expect(p.snapshotsAfter).toBe(5);
  });
});

describe("growth and projection helpers", () => {
  it("slopePerDay fits a line through the points (gaps allowed)", () => {
    expect(slopePerDay([{ day: 10, bytes: 100 }, { day: 11, bytes: 200 }, { day: 12, bytes: 300 }])).toBeCloseTo(100);
    expect(slopePerDay([{ day: 10, bytes: 100 }, { day: 14, bytes: 500 }])).toBeCloseTo(100);
    expect(slopePerDay([{ day: 1, bytes: 5 }])).toBeNull();
    expect(slopePerDay([{ day: 1, bytes: 5 }, { day: 2, bytes: 5 }])).toBe(0);
    expect(slopePerDay([{ day: 1, bytes: 9 }, { day: 2, bytes: 5 }])).toBeLessThan(0);
  });
  it("fullBy gives an ISO date, today when already full, null for no growth or more than 5 years", () => {
    const now = at("2026-12-05T12:00:00");
    expect(fullBy(0, 1000, 100, now)).toBe("2026-12-15");
    expect(fullBy(2000, 1000, 1, now)).toBe("2026-12-05");
    expect(fullBy(0, 1000, 0, now)).toBeNull();
    expect(fullBy(0, 1000, -5, now)).toBeNull();
    expect(fullBy(0, 1_000_000, 1, now)).toBeNull(); // 1,000,000 days
    expect(fullBy(0, 5 * 365, 1, now)).not.toBeNull();
  });
});

describe("uploads that were never committed", () => {
  it("do not make the storage limit remove history", () => {
    const snaps: ModelSnap[] = [];
    const events: ModelEvent[] = [];
    for (let i = 0; i < 5; i++) {
      snaps.push({ id: "s" + i, profile_id: "p", layer: "common", created_at: i * 1000, ref_parent: i ? "s" + (i - 1) : null, ref_base: i ? 0 : 1, manifest_blob: "m" + i, manifest_size: 1, head: i === 4 });
      events.push({ snapshot_id: "s" + i, blob_id: "b" + i, dead: 0, size: 10 });
      if (i) events.push({ snapshot_id: "s" + i, blob_id: "b" + (i - 1), dead: 1, size: 0 });
    }
    // 55 bytes are referenced and 50 more wait for the GC; the limit is 60
    expect(planAccount(snaps, events, OFF, 60, 105).limitRemove).toEqual([]);
    // over the limit by what is referenced: the oldest go, and only as many as that needs
    expect(planAccount(snaps, events, OFF, 40, 105).limitRemove).toEqual(["s0", "s1"]);
  });
});
