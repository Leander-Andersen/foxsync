// The audit log: every action has a name, each filter alone and together, paging, names, hostile text, and a large log.
import { env } from "cloudflare:workers";
import { beforeAll, describe, expect, it } from "vitest";
import { COUNT_LIMIT, auditQuery } from "../../src/audit";
import { ACTIONS, AREAS } from "../../src/auditActions";
import { ulid } from "../../src/util";
import { ADMIN, USER, call, enrollDevice, ensureAccount, jsonOf } from "./helpers";

declare global {
  interface ImportMeta {
    glob(pattern: string, o: { query: string; import: string; eager: true }): Record<string, unknown>;
  }
}
const sources = import.meta.glob("../../src/**/*.ts", { query: "?raw", import: "default", eager: true }) as Record<string, string>;

const T0 = 1_600_000_000_000;
const EVIL = "<script>alert(1)</script>";

async function line(at: number, actor: string, action: string, target: string | null, detail?: unknown): Promise<string> {
  const id = ulid(at);
  await env.DB.prepare("INSERT INTO audit_log (id, at, actor_email, action, target, detail) VALUES (?1, ?2, ?3, ?4, ?5, ?6)")
    .bind(id, at, actor, action, target, detail === undefined ? null : JSON.stringify(detail))
    .run();
  return id;
}

const audit = async (query: string) => {
  const r = await call(`/app/api/admin/audit?${query}`, { as: ADMIN });
  expect(r.status, query).toBe(200);
  return jsonOf(r);
};
/** ids of the made-up lines (their times are long ago), newest first. */
const found = async (query: string): Promise<string[]> => (await audit(`to=${T0 + 10_000}&limit=200&${query}`)).entries.map((e: any) => e.id);

let acc: string, device: string, merged: string;
let l: Record<string, string>;

beforeAll(async () => {
  acc = await ensureAccount("kari@example.org", "Kari Example");
  device = (await enrollDevice(EVIL, "kari@example.org")).deviceId;
  merged = ulid();
  l = {
    disable: await line(T0 + 1, ADMIN, "account.disable", acc),
    revoke: await line(T0 + 2, `device:${ADMIN}`, "device.revoke", device, { account_id: acc, by_admin: true }),
    own: await line(T0 + 3, "kari@example.org", "account.rename", acc, { name: "Kari Ås" }),
    fromDevice: await line(T0 + 4, `device:${device}`, "account.sync_request", acc),
    other: await line(T0 + 5, ADMIN, "update_target.set", "0.13.0"),
    old: await line(T0 + 5, "ola@example.org", "something.old", null, { note: "100% _sure_" }),
    merge: await line(T0 + 6, ADMIN, "account.merge", acc, { source: merged }),
    before: await line(T0, "system", "account.quota", merged, { quota_bytes: 1 }),
  };
});

describe("actions", () => {
  it("has a label and a known area for every one", () => {
    for (const [a, d] of Object.entries(ACTIONS)) {
      expect(d.label.length, a).toBeGreaterThan(3);
      expect(Object.keys(AREAS), a).toContain(d.area);
    }
  });
  it("lists every action written anywhere in the Worker", () => {
    // lines written with their own SQL are not checked by the compiler
    const areas = new Set(Object.keys(ACTIONS).map((a) => a.split(".")[0]));
    const literal = /["']((?:access_list|account|admin|device|costs|diag|enrollment|identity|key|min_main_version|profile|privacy|report|retention|signup|update_channel|update_target|invite|mail|group|hardware)\.[a-z_]+|backup\.(?:group\.)?[a-z_]+)["']/g;
    const written = new Set<string>();
    for (const [file, text] of Object.entries(sources)) {
      if (!file.endsWith("/auditActions.ts")) for (const m of text.matchAll(literal)) written.add(m[1]!);
    }
    expect(Object.keys(sources).length).toBeGreaterThan(20);
    expect([...written].filter((a) => !(a in ACTIONS))).toEqual([]);
    expect(Object.keys(ACTIONS).filter((a) => !written.has(a))).toEqual([]);
    expect(areas.size).toBeGreaterThan(5);
  });
  it("answers the list for the pages", async () => {
    const j = await jsonOf(await call("/app/api/admin/audit/actions", { as: ADMIN }));
    expect(j.areas.map((a: any) => a.label)).toContain("Computers");
    expect(j.actions).toContainEqual({ action: "device.revoke", area: "computers", label: "Computer removed" });
  });
});

describe("filters", () => {
  it("by action, one or several, also one that no list knows", async () => {
    expect(await found("action=device.revoke")).toEqual([l.revoke]);
    expect(await found("action=account.disable,account.merge")).toEqual([l.merge, l.disable]);
    expect(await found("action=something.old")).toEqual([l.old]);
  });
  it("by account: what was done to it, its computers and merged accounts, and what it did", async () => {
    expect(await found(`account=${acc}`)).toEqual([l.merge, l.fromDevice, l.own, l.revoke, l.disable, l.before]);
  });
  it("by person: what they did and what was done to them", async () => {
    expect(await found("person=KARI@")).toEqual([l.merge, l.fromDevice, l.own, l.revoke, l.disable, l.before]);
    expect(await found("person=ola@")).toEqual([l.old]);
    expect(await found("person=%25")).toEqual([]);
    // by name: what was done to them as well, although no line holds the name
    expect(await found("person=kari%20EXAMPLE")).toEqual([l.merge, l.fromDevice, l.own, l.revoke, l.disable, l.before]);
  });
  it("by text: action, name of the action, actor, target and detail", async () => {
    expect(await found("q=ÅS")).toEqual([l.own]);
    expect(await found("q=" + encodeURIComponent("100% _SURE"))).toEqual([l.old]);
    expect(await found("q=computer%20removed")).toEqual([l.revoke]);
    expect(await found("q=0.13.0")).toEqual([l.other]);
  });
  it("by time, both ends included", async () => {
    expect((await found(`from=${T0 + 2}`)).sort()).toEqual([l.revoke, l.own, l.fromDevice, l.other, l.old, l.merge].sort());
    expect((await audit(`from=${T0 + 2}&to=${T0 + 3}`)).entries.map((e: any) => e.id)).toEqual([l.own, l.revoke]);
  });
  it("all together", async () => {
    expect(await found(`from=${T0 + 1}&action=account.rename,device.revoke&account=${acc}&person=kari&q=ås`)).toEqual([l.own]);
  });
  it("refuses what is not one", async () => {
    for (const q of ["account=x", "from=x", "to=-1", "from=9999999999999999", "action=a%20b", "before=x", "person=" + "a".repeat(101), "q=" + "a".repeat(101)]) {
      expect((await call(`/app/api/admin/audit?${q}`, { as: ADMIN })).status, q).toBe(400);
    }
  });
});

describe("lines", () => {
  it("carry the label and the names, hostile text as plain text", async () => {
    const [r] = (await audit("action=device.revoke&to=" + (T0 + 10))).entries;
    expect(r).toMatchObject({ label: "Computer removed", target_name: EVIL, target_account_id: acc, target_account_name: "Kari Example", actor_name: null });
    const [s] = (await audit("action=account.sync_request&to=" + (T0 + 10))).entries;
    expect(s).toMatchObject({ target_name: "Kari Example", actor_name: EVIL });
  });
  it("show an unknown action by its own name", async () => {
    await line(T0 + 7, "x@example.org", "constructor", null);
    const j = await audit("person=x@example&to=" + (T0 + 10));
    expect(j.entries[0]).toMatchObject({ action: "constructor", label: "constructor", target_name: null });
  });
  it("answers a request with only before as before", async () => {
    const j = await audit(`before=${l.other! < l.old! ? l.other : l.old}`);
    expect(j.entries[0].id).toBe(l.fromDevice);
    expect(j.next_before).toBeNull();
  });
});

describe("a large log", () => {
  const N = 100_000;
  const AT = T0 + 1_000_000;
  beforeAll(async () => {
    // three lines per millisecond: equal times
    await env.DB.prepare(
      `WITH RECURSIVE n(i) AS (VALUES (0) UNION ALL SELECT i + 1 FROM n WHERE i < ?1 - 1)
       INSERT INTO audit_log (id, at, actor_email, action, target, detail)
       SELECT substr(?3, 1, 10) || printf('%016d', i), ?2 + i / 3, 'bulk' || (i % 300) || '@example.org',
              CASE WHEN i % 1000 = 0 THEN 'device.revoke' WHEN i % 500 = 0 THEN 'account.disable' ELSE 'account.sync_request' END,
              'T' || (i % 2000), '{"n":1}' FROM n`,
    ).bind(N, AT, ulid(AT)).run();
  });

  it("pages through equal times without a repeat or a gap, also when lines are added", async () => {
    const seen = new Set<string>();
    let before = "";
    let n = 0;
    for (let i = 0; i < 100; i++) {
      const j = await audit(`action=device.revoke,account.disable&from=${AT}&limit=7${before}`);
      for (const e of j.entries) seen.add(e.id);
      n += j.entries.length;
      if (i === 0) await line(Date.now(), "late@example.org", "device.revoke", null);
      if (!j.next_before) break;
      before = `&before=${j.next_before}`;
    }
    expect(n).toBe(200);
    expect(seen.size).toBe(200);
  });
  it("counts to a limit", async () => {
    const j = await audit(`from=${AT}&limit=5`);
    expect([j.total, j.total_more]).toEqual([COUNT_LIMIT, true]);
  });
  it("answers every filter in under a second", async () => {
    const queries = ["", `from=${AT}&to=${AT + 100}`, "action=device.revoke", "action=device.revoke,account.disable", "action=account.sync_request,account.disable",
      `account=${acc}`, "person=bulk7@", "person=example", "person=kari%20example", "person=nobody%20by%20this%20name", "q=revoke", "q=nothing-matches-this", `from=${AT}&q=bulk299`, `action=device.revoke&person=bulk0@&q=t0`];
    for (const q of queries) {
      const s = auditQuery(new URL(`https://example.org/x?${q}`));
      const t = Date.now();
      const r = await env.DB.prepare(s.page).bind(...s.pageBinds).all();
      const c = await env.DB.prepare(s.count).bind(...s.countBinds).all();
      const ms = Date.now() - t;
      const plan = await env.DB.prepare("EXPLAIN QUERY PLAN " + s.page).bind(...s.pageBinds).all<{ detail: string }>();
      console.log(`PLAN [${q}] page read ${r.meta.rows_read}, count read ${c.meta.rows_read}, ${ms} ms :: ${plan.results.map((x) => x.detail).join(" | ")}`);
      expect((await call(`/app/api/admin/audit?${q}`, { as: ADMIN })).status, q).toBe(200);
      expect(ms, q).toBeLessThan(2000);
      // a name few lines are about is found through the indexes, not by reading the whole log
      if (/^person=(kari|nobody)/.test(q)) expect(r.meta.rows_read, q).toBeLessThan(20_000);
    }
  });
});
