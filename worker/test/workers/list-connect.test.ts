// The login list connected from the admin page (DESIGN section 100), against a made-up Cloudflare with several lists.
import { describe, expect, it, beforeEach, afterEach } from "vitest";
import { setListFetchForTests } from "../../src/accessList";
import { A, TOKEN, ACCOUNT, all, one, q, env, freshKit, invite, run, list, session, withList } from "./invitekit";
import { ADMIN, call, ensureAccount, freshEmail, jsonOf, type TestEnv } from "./helpers";

freshKit();

const OLD = "11111111-2222-3333-4444-555555555555";
const NEW = "99999999-8888-7777-6666-555555555555";
const HOSTS = "22222222-2222-2222-2222-222222222222";
const EXPIRES = "2027-03-01T00:00:00Z";

const cf = {
  lists: new Map<string, { name: string; type: string; items: string[] }>(),
  seeAccounts: true,
  status: 200,
  token: TOKEN,
};

const fake = (async (input: RequestInfo | URL, init?: RequestInit) => {
  const url = new URL(String(input));
  expect(url.origin).toBe("https://api.cloudflare.com");
  expect(init?.redirect).toBe("manual");
  expect(init?.signal).toBeDefined();
  const fail = (status: number) => Response.json({ success: false, errors: [{ message: "quoting " + TOKEN }] }, { status });
  if (cf.status !== 200) return fail(cf.status);
  if (new Headers(init?.headers).get("authorization") !== "Bearer " + cf.token) return fail(403);
  const ok = (result: unknown, extra: object = {}) => Response.json({ success: true, result, ...extra });
  const path = url.pathname.replace("/client/v4", "");
  if (path === "/accounts") return cf.seeAccounts ? ok([{ id: ACCOUNT, name: "Example" }]) : fail(403);
  if (path === "/user/tokens/verify") return ok({ id: "1", status: "active", expires_on: EXPIRES });
  const m = new RegExp(`^/accounts/${ACCOUNT}/gateway/lists(?:/([0-9a-f-]+))?(/items)?$`).exec(path);
  if (!m) return fail(403);
  const [, id, items] = m;
  const shape = (key: string) => ({ id: key, name: cf.lists.get(key)!.name, type: cf.lists.get(key)!.type, count: cf.lists.get(key)!.items.length });
  if (!id) {
    if (init?.method === "POST") {
      const body = JSON.parse(String(init.body));
      cf.lists.set(NEW, { name: body.name, type: body.type, items: [] });
      return ok(shape(NEW));
    }
    return ok([...cf.lists.keys()].map(shape));
  }
  const l = cf.lists.get(id);
  if (!l) return fail(404);
  if (items) return ok(l.items.map((value) => ({ value })), { result_info: { total_count: l.items.length } });
  if (init?.method === "PATCH") {
    const body = JSON.parse(String(init.body));
    l.items = l.items.filter((v) => !(body.remove ?? []).includes(v)).concat((body.append ?? []).map((a: { value: string }) => a.value));
    return ok({});
  }
  return ok(shape(id));
}) as typeof fetch;

beforeEach(async () => {
  cf.lists = new Map([
    [OLD, { name: "foxsync-people", type: "EMAIL", items: [] }],
    [NEW, { name: "other", type: "EMAIL", items: [] }],
    [HOSTS, { name: "hosts", type: "DOMAIN", items: [] }],
  ]);
  cf.seeAccounts = true;
  cf.status = 200;
  cf.token = TOKEN;
  setListFetchForTests(fake);
  await q("UPDATE access_list_link SET token_box = NULL, cf_account = NULL, list_id = NULL, list_name = NULL, token_expires_at = NULL, notes_list = NULL, notes_name = NULL, updated_at = 0").run();
  await q("DELETE FROM access_list_parked").run();
  await q("DELETE FROM access_list_additions").run();
  await q("DELETE FROM audit_log WHERE action LIKE 'access_list.%'").run();
});
afterEach(() => setListFetchForTests(null));

const post = (path: string, json: unknown, e: TestEnv = env(), as = ADMIN) => call(`${A}/access-list/${path}`, { method: "POST", as, json }, e);
const connect = (list_id: string, more: object = {}, e: TestEnv = env()) => post("connect", { token: TOKEN, account_id: ACCOUNT, list_id, ...more }, e);
const connected = async (id: string) => {
  const r = await connect(id);
  expect(r.status, await r.clone().text()).toBe(200);
  return jsonOf(r);
};
const disconnect = (e: TestEnv = env()) => call(`${A}/access-list/connection`, { method: "DELETE", as: ADMIN, json: {} }, e);
const state = async (e: TestEnv = env()) => (await list("?limit=1", e)).list;
const items = (id: string) => [...cf.lists.get(id)!.items].sort();
const column = async (sql: string) => (await all<{ email: string }>(sql)).map((r) => r.email).sort();
const code = async (r: Response) => [r.status, (await jsonOf(r)).error];

describe("connecting on the page", () => {
  it("finds the account and the email lists, and stores nothing", async () => {
    const r = await jsonOf(await post("discover", { token: TOKEN }));
    expect(r.account_id).toBe(ACCOUNT);
    expect(r.lists.map((l: { name: string }) => l.name)).toEqual(["foxsync-people", "other"]);
    expect((await one("SELECT token_box FROM access_list_link")).token_box).toBeNull();
  });

  it("asks for the account id when the token may not list accounts", async () => {
    cf.seeAccounts = false;
    expect(await jsonOf(await post("discover", { token: TOKEN }))).toEqual({ accounts: [], account_id: null, lists: [] });
    expect((await jsonOf(await post("discover", { token: TOKEN, account_id: ACCOUNT }))).lists).toHaveLength(2);
  });

  it("says only the kind of a failure, never the token", async () => {
    for (const [status, kind] of [[401, "list_token_refused"], [400, "list_token_refused"], [429, "list_rate_limited"], [302, "list_unreachable"]] as const) {
      cf.status = status;
      const r = await post("discover", { token: TOKEN, account_id: ACCOUNT });
      const text = await r.text();
      expect([status, r.status, JSON.parse(text).error]).toEqual([status, 502, kind]);
      expect(text).not.toContain(TOKEN);
    }
  });

  it("takes nothing hostile", async () => {
    expect(await code(await post("discover", { token: "a b\r\nx-y: 1 and more of it here" }))).toEqual([400, "invalid_token"]);
    expect(await code(await post("discover", { token: TOKEN, account_id: "../../x" }))).toEqual([400, "invalid_account_id"]);
    expect(await code(await connect("../" + OLD))).toEqual([400, "invalid_list_id"]);
    expect(await code(await connect(HOSTS))).toEqual([409, "list_not_email"]);
    expect(await code(await post("connect", { token: TOKEN, list_id: OLD }))).toEqual([400, "invalid_account_id"]);
  });

  it("is for administrators, with a SETTINGS_KEY, and not over the Worker secrets", async () => {
    const somebody = freshEmail("nobody");
    await ensureAccount(somebody);
    expect((await post("discover", { token: TOKEN }, env(), somebody)).status).toBe(403);
    expect((await post("connect", { token: TOKEN, account_id: ACCOUNT, list_id: OLD }, env(), somebody)).status).toBe(403);
    expect((await call(`${A}/access-list/connection`, { method: "DELETE", as: somebody, json: {} }, env())).status).toBe(403);
    expect((await call(`${A}/access-list/former/unknown`, { method: "DELETE", as: somebody, json: {} }, env())).status).toBe(403);
    const bare = env({ SETTINGS_KEY: undefined });
    expect(await code(await post("discover", { token: TOKEN }, bare))).toEqual([409, "no_settings_key"]);
    expect((await state(bare)).settings_key).toBe("no_settings_key");
    expect(await code(await connect(OLD, {}, withList()))).toEqual([409, "list_from_secrets"]);
    expect(await code(await post("discover", { token: TOKEN }, withList()))).toEqual([409, "list_from_secrets"]);
    expect(await state(withList())).toMatchObject({ source: "secrets", configured: true, locked: null });
  });

  it("stores the token sealed, shows it nowhere, and puts the invited on the list", async () => {
    const e = freshEmail("inv");
    await connected(OLD);
    await invite([{ email: e }], env(), false);
    await run();
    expect(items(OLD)).toEqual([e]);
    const row = await one("SELECT * FROM access_list_link");
    expect(row.token_box).toMatch(/^v1\./);
    const shown = JSON.stringify([row, await list(), await all("SELECT * FROM audit_log"), await jsonOf(await call(`${A}/access-list/check`, { as: ADMIN }, env()))]);
    expect(shown).not.toContain(TOKEN);
    expect(await state()).toMatchObject({ source: "page", name: "foxsync-people", used: 1, token_expires_at: Date.parse(EXPIRES), last_error: null });
    expect((await one("SELECT COUNT(*) AS n FROM audit_log WHERE action = 'access_list.connect'")).n).toBe(1);
  });

  it("a sealed token is good for nothing else", async () => {
    await connected(OLD);
    // moved to another list in the database: it is not sent there
    await q("UPDATE access_list_link SET list_id = ?1", NEW).run();
    expect(await state()).toMatchObject({ configured: false, source: "page", locked: "invalid_box" });
    await q("UPDATE access_list_link SET list_id = ?1", OLD).run();
    expect(await state(env({ SETTINGS_KEY: btoa("z".repeat(32)) }))).toMatchObject({ configured: false, locked: "settings_key_changed" });
  });

  it("makes a new list, once", async () => {
    cf.lists = new Map();
    const r = await post("connect", { token: TOKEN, account_id: ACCOUNT, create: true });
    expect((await jsonOf(r)).list_name).toBe("foxsync-people");
    expect(cf.lists.get(NEW)).toMatchObject({ name: "foxsync-people", type: "EMAIL" });
    expect(await code(await post("connect", { token: TOKEN, account_id: ACCOUNT, create: true }))).toEqual([409, "list_name_taken"]);
  });

  it("says that the token is refused or the list is gone", async () => {
    await connected(OLD);
    cf.token = "another-token-of-the-made-up-cloudflare";
    await call(`${A}/access-list/check`, { as: ADMIN }, env());
    expect((await state()).last_error).toBe("token_refused");
    cf.token = TOKEN;
    cf.lists.delete(OLD);
    await call(`${A}/access-list/check`, { as: ADMIN }, env());
    expect((await state()).last_error).toBe("list_not_found");
  });

  it("disconnects and leaves the list as it is", async () => {
    const e = freshEmail("stays");
    await connected(OLD);
    await invite([{ email: e }], env(), false);
    await run();
    expect((await disconnect()).status).toBe(200);
    await run();
    expect(items(OLD)).toEqual([e]);
    expect(await state()).toMatchObject({ configured: false, source: null, locked: null });
    expect(await column("SELECT email FROM access_list_ours")).toEqual([e]);
    expect((await one("SELECT token_box FROM access_list_link")).token_box).toBeNull();
    // the same list again: what foxsync added is still its own
    await connected(OLD);
    expect(await column("SELECT email FROM access_list_ours")).toEqual([e]);
  });
});

describe("another list", () => {
  it("removes nothing put there by hand, keeps the notes of the old one and takes them up again", async () => {
    const [open, gone] = [freshEmail("open"), freshEmail("gone")];
    await connected(OLD);
    await invite([{ email: open }, { email: gone }], env(), false);
    await run();
    expect(items(OLD)).toEqual([open, gone].sort());
    // by hand on the other list: one that foxsync also added to the old one
    cf.lists.get(NEW)!.items = [gone];

    const r = await connected(NEW);
    expect(r.left_on_old_list).toBe(2);
    await run();
    expect(items(NEW)).toEqual([gone, open].sort());
    expect(await column("SELECT email FROM access_list_ours")).toEqual([open]);
    await call(`${A}/invites/${encodeURIComponent(gone)}`, { method: "DELETE", as: ADMIN, json: {} }, env());
    await run();
    expect(items(NEW)).toContain(gone);
    expect((await state()).former).toEqual([{ list_id: OLD.replaceAll("-", ""), name: "foxsync-people", count: 2, addresses: [gone, open].sort() }]);

    await connected(OLD);
    await run();
    // the withdrawn one is taken off the old list now; the open one stays
    expect(items(OLD)).toEqual([open]);
    expect((await state()).former.map((f: { name: string }) => f.name)).toEqual(["other"]);
    expect((await call(`${A}/access-list/former/${NEW}`, { method: "DELETE", as: ADMIN, json: {} }, env())).status).toBe(200);
    expect((await state()).former).toEqual([]);
    expect(items(NEW)).toContain(open);
  });

  it("keeps no address of a deleted account, and says once what is left to do by hand", async () => {
    const [first, pending] = [freshEmail("del"), freshEmail("delp")];
    const account = async (address: string) => {
      await invite([{ email: address }], env(), false);
      return (await session(address)).account.id as string;
    };
    await connected(OLD);
    const [a, b] = [await account(first), await account(pending)];
    await run();
    await connected(NEW);
    // first is parked under the old list now
    const remove = async (id: string, confirm: string) => {
      const r = await call(`${A}/accounts/${id}/delete`, { method: "POST", as: ADMIN, json: { confirm } }, env());
      expect(r.status).toBe(202);
      return jsonOf(r);
    };
    expect((await remove(a, first)).remove_by_hand).toEqual([{ list_name: "foxsync-people", addresses: [first] }]);
    expect((await state()).former).toMatchObject([{ count: 1, addresses: [pending] }]);
    // a deleted account's removal that still waits is not parked at the next change
    expect((await post("add", { emails: [pending] })).status).toBe(200);
    expect(items(NEW)).toEqual([pending]);
    // its note under the old list goes too; on the connected list the removal waits
    expect((await remove(b, pending)).remove_by_hand).toEqual([{ list_name: "foxsync-people", addresses: [pending] }]);
    const r = await connected(OLD);
    expect(r.remove_by_hand).toEqual([pending]);
    expect((await state()).former).toEqual([]);
  });

  it("forgets an old list after 90 days", async () => {
    const day = 24 * 3600_000;
    await q("INSERT INTO access_list_parked (list_id, email, parked_at) VALUES ('x', 'a@example.org', ?1), ('x', 'b@example.org', ?2)", Date.now() - 91 * day, Date.now() - 89 * day).run();
    await connected(OLD);
    await run();
    expect(await column("SELECT email FROM access_list_parked")).toEqual(["b@example.org"]);
  });

  it("the same holds when the Worker secrets name it", async () => {
    const e = freshEmail("sec");
    await connected(NEW);
    await invite([{ email: e }], env(), false);
    await run();
    await disconnect();
    cf.lists.get(OLD)!.items = ["hand@example.net"];
    await run(withList());
    expect(items(OLD)).toEqual([e, "hand@example.net"].sort());
    expect(await column("SELECT email FROM access_list_ours")).toEqual([e]);
    expect((await state(withList())).former).toMatchObject([{ name: "other", count: 1 }]);
  });

  it("waits while the list's job runs", async () => {
    await q("UPDATE invite_state SET list_lease = ?1", Date.now() + 60_000).run();
    expect(await code(await connect(OLD))).toEqual([409, "list_busy"]);
  });
});

describe("an address attached to an account", () => {
  const attach = async (e: TestEnv) => {
    const [first, second] = [freshEmail("acc"), freshEmail("second")];
    await ensureAccount(first);
    const id = (await session(first)).account.id;
    const r = await call(`${A}/accounts/${id}/identities`, { method: "POST", as: ADMIN, json: { email: second } }, e);
    expect(r.status).toBe(201);
    return { id, second, answer: await jsonOf(r) };
  };
  const detach = (id: string, email: string, e: TestEnv) => call(`${A}/accounts/${id}/identities/${encodeURIComponent(email)}`, { method: "DELETE", as: ADMIN }, e);

  it("goes on the list by itself, and off again when detached", async () => {
    await connected(OLD);
    const { id, second, answer } = await attach(env());
    expect(answer.login_list).toBe("adding");
    await run();
    expect(items(OLD)).toEqual([second]);
    expect(await column("SELECT email FROM access_list_additions")).toEqual([]);
    expect((await jsonOf(await detach(id, second, env()))).login_list).toBe("leaving");
    await run();
    expect(items(OLD)).toEqual([]);
  });

  it("is not queued without a list, and leaves the queue when detached first", async () => {
    expect((await attach(env())).answer.login_list).toBe("no_list");
    await connected(OLD);
    cf.status = 500;
    const { id, second } = await attach(env());
    expect(await column("SELECT email FROM access_list_additions")).toEqual([second]);
    await detach(id, second, env());
    expect(await column("SELECT email FROM access_list_additions")).toEqual([]);
  });
});
