// The administrator's lists with several hundred accounts: search, filters, sorting, paging; who may read them; and
// that an account being deleted takes no merge, address, approval or enabling.
import { env } from "cloudflare:workers";
import { beforeAll, describe, expect, it } from "vitest";
import { encodeCursor, foldText } from "../../src/paging";
import { ulid } from "../../src/util";
import { ADMIN, USER, call, enrollDevice, jsonOf, type Dev } from "./helpers";

const N = 320;
const FIRST = ["Kari", "Ola", "Åse", "Øystein", "Ærlig", "Nils", "Per", "Ida"];
const LAST = ["Example", "Østby", "Åsen", "Berg_Vik", "100% Sure", "Lie"];
const T0 = 1_700_000_000_000;

type Acc = { id: string; name: string; email: string; used: number; seen: number; created: number; state: string };
const made: Acc[] = [];
// computers of an administrator and of somebody else; enrolled before the sign-up requests fill their limit
let boss: Dev, other: Dev;

async function seed(i: number, o: Partial<Acc> = {}): Promise<Acc> {
  const a: Acc = {
    id: ulid(),
    // every name three times or so: paging must cope with equal sort values
    name: `${FIRST[i % FIRST.length]} ${LAST[i % LAST.length]} ${i % 100}`,
    email: `p${i}@example.org`,
    used: (i % 7) * 1000,
    seen: i % 5 === 0 ? 0 : T0 + (i % 11) * 1000,
    created: T0 + (i % 13),
    state: i % 10 === 3 ? "disabled" : i % 50 === 7 ? "deleting" : "active",
    ...o,
  };
  const stmts = [
    env.DB.prepare("INSERT INTO accounts (id, name, created_at, used_bytes, disabled_at, deleting_at) VALUES (?1, ?2, ?3, ?4, ?5, ?6)").bind(
      a.id, a.name, a.created, a.used, a.state === "active" ? null : T0, a.state === "deleting" ? T0 : null),
    env.DB.prepare("INSERT INTO identities (email, account_id, created_at) VALUES (?1, ?2, ?3)").bind(a.email, a.id, a.created),
  ];
  if (a.seen) {
    stmts.push(env.DB.prepare("INSERT INTO devices (id, name, pubkey, created_at, last_seen_at, account_id) VALUES (?1, 'DESKTOP', 'x', ?2, ?3, ?4)").bind(ulid(), T0, a.seen, a.id));
  }
  await env.DB.batch(stmts);
  made.push(a);
  return a;
}

const list = async (query: string, as = ADMIN) => {
  const r = await call(`/app/api/admin/accounts?${query}`, { as });
  expect(r.status, query).toBe(200);
  return jsonOf(r);
};

/** Every row of the list, page by page; `between` runs after the first page. */
async function all(path: string, key: string, limit: number, between?: () => Promise<unknown>): Promise<any[]> {
  const out: any[] = [];
  let cursor = "";
  for (let n = 0; n < 500; n++) {
    const r = await call(`${path}&limit=${limit}${cursor}`, { as: ADMIN });
    expect(r.status).toBe(200);
    const j = await jsonOf(r);
    out.push(...j[key]);
    if (n === 0) await between?.();
    if (!j.next_cursor) return out;
    cursor = `&cursor=${j.next_cursor}`;
  }
  throw new Error("no end");
}

const ids = (rows: { id: string }[]) => rows.map((r) => r.id);

beforeAll(async () => {
  boss = await enrollDevice("DESKTOP", ADMIN);
  other = await enrollDevice("DESKTOP", USER);
  for (let i = 0; i < N; i++) await seed(i);
});

describe("accounts: search", () => {
  const search = async (q: string) => ids((await all(`/app/api/admin/accounts?q=${encodeURIComponent(q)}`, "accounts", 200))).sort();
  const want = (f: (a: Acc) => boolean) => made.filter(f).map((a) => a.id).sort();

  it("finds by part of a name or an address, every word, æøå in either case", async () => {
    expect(await search("østby")).toEqual(want((a) => a.name.includes("Østby")));
    expect(await search("ØSTBY")).toEqual(want((a) => a.name.includes("Østby")));
    expect(await search("ås")).toEqual(want((a) => foldText(a.name).includes("ås")));
    expect(await search("ærl ÅSEN")).toEqual(want((a) => a.name.startsWith("Ærlig Åsen")));
    expect(await search("p17@")).toEqual(want((a) => a.email === "p17@example.org"));
    // one word in the name, the other in the address
    expect(await search("kari p48@")).toEqual(want((a) => a.email === "p48@example.org" && a.name.startsWith("Kari")));
  });
  it("takes % and _ as they are", async () => {
    expect(await search("%")).toEqual(want((a) => a.name.includes("%")));
    expect(await search("g_V")).toEqual(want((a) => a.name.includes("Berg_Vik")));
    expect(await search("p_7")).toEqual([]);
  });
  it("finds by a second address and lists all addresses", async () => {
    const a = made[1]!;
    await env.DB.prepare("INSERT INTO identities (email, account_id, created_at) VALUES ('second-address@example.org', ?1, ?2)").bind(a.id, T0 + 100).run();
    const j = await list("limit=10&q=second-addr");
    expect(j.total).toBe(1);
    expect(j.accounts[0].identities).toEqual([a.email, "second-address@example.org"]);
  });
  it("takes a search of 100 characters, not more", async () => {
    expect((await list("limit=5&q=" + "a".repeat(100))).accounts).toEqual([]);
    expect((await call("/app/api/admin/accounts?limit=5&q=" + "a".repeat(101), { as: ADMIN })).status).toBe(400);
  });
});

describe("accounts: paging, filters and sorting", () => {
  it("gives every account once, in order, for each sort", async () => {
    const total = (await list("limit=1")).total;
    for (const sort of ["name", "created", "storage", "seen"]) {
      const rows = await all(`/app/api/admin/accounts?sort=${sort}`, "accounts", 7);
      expect(rows.length, sort).toBe(total);
      expect(new Set(ids(rows)).size, sort).toBe(total);
      const norwegian = (s: string) => s.replace(/æ/g, "{").replace(/ø/g, "|").replace(/å/g, "}");
      const key = (r: any): string | number => sort === "name" ? norwegian(foldText(r.name)) : sort === "created" ? r.created_at : sort === "storage" ? -r.used_bytes : -(r.last_seen_at ?? 0);
      for (let i = 1; i < rows.length; i++) expect(key(rows[i - 1]) <= key(rows[i]), `${sort} at ${i}`).toBe(true);
    }
  });
  it("sorts names the Norwegian way: æ, ø, å after z, also from page to page", async () => {
    const names = ["Qq Zed", "Qq Ærlig", "Qq Øystein", "Qq Åse", "Qq Adam", "Qq zz", "Qq ås"];
    for (const [i, name] of names.entries()) await seed(i, { name, email: `order${i}@example.org` });
    const rows = await all("/app/api/admin/accounts?sort=name&q=order", "accounts", 1);
    expect(rows.map((r) => r.name)).toEqual(["Qq Adam", "Qq Zed", "Qq zz", "Qq Ærlig", "Qq Øystein", "Qq ås", "Qq Åse"]);
  });
  it("repeats and skips nothing when accounts are added while paging", async () => {
    for (const sort of ["name", "created", "storage", "seen"]) {
      const before = ids(await all(`/app/api/admin/accounts?sort=${sort}`, "accounts", 200));
      const rows = await all(`/app/api/admin/accounts?sort=${sort}`, "accounts", 25, async () => {
        await seed(9001, { name: "Aaa first", email: `first-${sort}@example.org`, created: 1, used: 10 ** 9, seen: T0 * 2 });
        await seed(9002, { name: "Ååå last", email: `last-${sort}@example.org`, created: T0 * 2, used: 0, seen: 0 });
      });
      expect(new Set(ids(rows)).size, sort).toBe(rows.length);
      for (const id of before) expect(ids(rows), sort).toContain(id);
    }
  });
  it("filters by state, with the total of the filter", async () => {
    for (const state of ["active", "disabled", "deleting"]) {
      const rows = await all(`/app/api/admin/accounts?state=${state}`, "accounts", 50);
      for (const r of rows) {
        expect(r.deleting_at !== null).toBe(state === "deleting");
        if (state !== "deleting") expect(r.disabled_at !== null).toBe(state === "disabled");
      }
      expect((await list(`limit=1&state=${state}`)).total).toBe(rows.length);
    }
    const q = await list("limit=2&state=disabled&q=example");
    expect(q.total).toBe(made.filter((a) => a.state === "disabled" && foldText(a.name + " " + a.email).includes("example")).length);
  });
  it("gives counts, limit and group of the accounts on the page", async () => {
    const d = await enrollDevice("DESKTOP", "counts@example.org");
    const acc = (await env.DB.prepare("SELECT account_id AS id FROM identities WHERE email = ?1").bind(d.email).first<{ id: string }>())!.id;
    await env.DB.batch([
      env.DB.prepare("INSERT INTO backup_groups VALUES ('G1', 'Office', 1,0,0,0,0,0, NULL, 1, 1, NULL)"),
      env.DB.prepare("UPDATE accounts SET backup_group_id = 'G1', used_bytes = 5, quota_bytes = 200000000 WHERE id = ?1").bind(acc),
    ]);
    const [a] = (await list("limit=10&q=counts@")).accounts;
    expect(a).toMatchObject({ id: acc, device_count: 1, profile_count: 0, bytes: 5, used_bytes: 5, limit_bytes: 200000000, deleting_at: null, backup_group: { id: "G1", name: "Office" } });
    expect(a.last_seen_at).toBeGreaterThan(0);
    const one = await jsonOf(await call(`/app/api/admin/accounts/${acc}`, { as: ADMIN }));
    expect(one).toMatchObject({ backup_group: { id: "G1", name: "Office" }, deleting_at: null });
  });
  it("answers a request without limit as before: 500 at most, by creation, no cursor", async () => {
    const j = await list("q=nobody-at-all&sort=nonsense");
    expect(Object.keys(j)).toEqual(["accounts"]);
    expect(j.accounts.length).toBe((await list("limit=1")).total);
    const created = j.accounts.map((a: any) => a.created_at);
    expect(created).toEqual([...created].sort((a, b) => a - b));
    expect(j.accounts[0]).toHaveProperty("identities");
  });
  it("refuses a broken cursor, sort, state or limit", async () => {
    const next = (await list("limit=1&sort=name")).next_cursor;
    for (const q of ["limit=1&cursor=%21", `limit=1&cursor=${encodeCursor(["name", 1, "x"])}`, `limit=1&sort=created&cursor=${next}`,
      `limit=1&cursor=${encodeCursor(["x"])}`, "limit=1&sort=__proto__", "limit=1&state=constructor", "limit=x"]) {
      expect((await call(`/app/api/admin/accounts?${q}`, { as: ADMIN })).status, q).toBe(400);
    }
  });
});

describe("sign-up requests", () => {
  beforeAll(async () => {
    const stmts = [];
    for (let i = 0; i < 260; i++) {
      stmts.push(env.DB.prepare("INSERT INTO signup_requests (email, status, created_at) VALUES (?1, ?2, ?3)").bind(
        `ask${i}@example.org`, i % 4 === 0 ? "denied" : "pending", T0 + (i % 9)));
    }
    await env.DB.batch(stmts);
  });
  it("pages newest first, also when one is added meanwhile, with search and status", async () => {
    const rows = await all("/app/api/admin/signups?status=pending", "signups", 13, () =>
      env.DB.prepare("INSERT INTO signup_requests (email, status, created_at) VALUES ('newest@example.org', 'pending', ?1)").bind(T0 * 2).run());
    expect(rows.length).toBe(195);
    expect(new Set(rows.map((r) => r.email)).size).toBe(195);
    const j = await jsonOf(await call("/app/api/admin/signups?status=all&limit=3&q=ASK25", { as: ADMIN }));
    expect(j.total).toBe(11);
    expect(j.signups.length).toBe(3);
  });
  it("answers without limit as before", async () => {
    const j = await jsonOf(await call("/app/api/admin/signups", { as: ADMIN }));
    expect(Object.keys(j)).toEqual(["signups"]);
    expect(j.signups.length).toBe(196);
  });
});

describe("who may read the lists", () => {
  const PATHS = ["accounts?limit=5", "signups?limit=5", "audit?limit=5", "audit/actions"];
  it("refuses people who are no administrators, on the website", async () => {
    for (const p of PATHS) expect((await call(`/app/api/admin/${p}`, { as: USER })).status, p).toBe(403);
  });
  it("gives an administrator's computer the same, and no other computer anything", async () => {
    for (const p of PATHS) {
      expect((await call(`/api/admin/${p}`, { token: boss.access })).status, p).toBe(200);
      expect((await call(`/api/admin/${p}`, { token: other.access })).status, p).toBe(403);
      expect((await call(`/api/admin/${p}`)).status, p).toBe(401);
    }
  });
});

describe("an account being deleted", () => {
  it("takes no merge, address, approval or enabling", async () => {
    const gone = await seed(1, { name: "Gone", email: "gone@example.org", state: "deleting" });
    const live = await seed(1, { name: "Live", email: "live@example.org", state: "active" });
    await env.DB.prepare("INSERT INTO signup_requests (email, status, created_at) VALUES ('wants-in@example.org', 'pending', 1)").run();
    const post = async (path: string, json?: unknown) => {
      const r = await call(path, { method: "POST", as: ADMIN, json: json ?? {} });
      return [r.status, (await jsonOf(r)).error];
    };
    const refused = [409, "account_deleting"];
    expect(await post(`/app/api/admin/accounts/${gone.id}/merge`, { source: live.id })).toEqual(refused);
    expect(await post(`/app/api/admin/accounts/${live.id}/merge`, { source: gone.id })).toEqual(refused);
    expect(await post(`/app/api/admin/accounts/${gone.id}/identities`, { email: "more@example.org" })).toEqual(refused);
    expect(await post(`/app/api/admin/signups/wants-in%40example.org/approve`, { account_id: gone.id })).toEqual(refused);
    expect(await post(`/app/api/admin/accounts/${gone.id}/enable`)).toEqual(refused);
    const rows = await env.DB.prepare("SELECT COUNT(*) AS n FROM identities WHERE account_id IN (?1, ?2)").bind(gone.id, live.id).first<{ n: number }>();
    expect(rows!.n).toBe(2);
    expect((await env.DB.prepare("SELECT disabled_at FROM accounts WHERE id = ?1").bind(gone.id).first<{ disabled_at: number }>())!.disabled_at).not.toBeNull();
  });
});
