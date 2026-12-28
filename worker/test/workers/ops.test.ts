import { env } from "cloudflare:workers";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setReleasePubkeyForTests } from "../../src/agent";
import { resetSchemaMemo } from "../../src/schema";
import { resetTargetCache } from "../../src/target";
import worker from "../../src/index";
import { ADMIN, ORIGIN, baseEnv, call, ensureAccount, type TestEnv } from "./helpers";

// What a request costs in round trips. D1 answers in well under a millisecond and R2 does not, so on the live server
// the time of a request is the number of things it waits for, one after another.

let pem = "";
let pair: CryptoKeyPair;
const b64 = (u: Uint8Array) => btoa(String.fromCharCode(...u));
const sign = async (text: string) => b64(new Uint8Array(await crypto.subtle.sign({ name: "Ed25519" }, pair.privateKey, new TextEncoder().encode(text)))) + "\n";
const put = async (key: string, text: string) => {
  await env.BLOBS.put(key, text);
  await env.BLOBS.put(key + ".sig", await sign(text));
};
const manifest = (v: string) => JSON.stringify({ version: v, files: { "foxsync-linux-amd64": {}, "foxsync-windows-amd64.exe": {} } });
const VERSIONS = ["0.12.0", "0.13.0-b.1", "0.13.0-b.2", "0.13.0-b.3", "0.13.0"];

/** The environment with every R2 call and D1 round trip counted; `delay` makes each one last that long. */
function counted(delay = 0) {
  const n = { r2: 0, d1: 0, verify: 0 };
  const wait = async <T>(k: "r2" | "d1", f: () => Promise<T>) => {
    n[k]++;
    if (delay) await new Promise((r) => setTimeout(r, delay));
    return f();
  };
  const real = baseEnv();
  const BLOBS = new Proxy(real.BLOBS, {
    get: (t, k) => {
      const f = Reflect.get(t, k);
      return typeof f === "function" ? (...a: unknown[]) => wait("r2", () => (f as Function).apply(t, a)) : f;
    },
  });
  const raw = new WeakMap<object, D1PreparedStatement>();
  const stmt = (s: D1PreparedStatement): D1PreparedStatement => {
    const w = {
      bind: (...a: unknown[]) => stmt(s.bind(...a)),
      first: (...a: []) => wait("d1", () => s.first(...a)),
      all: () => wait("d1", () => s.all()),
      run: () => wait("d1", () => s.run()),
      raw: () => wait("d1", () => s.raw()),
    } as unknown as D1PreparedStatement;
    raw.set(w, s);
    return w;
  };
  const DB = { prepare: (q: string) => stmt(real.DB.prepare(q)), batch: (l: D1PreparedStatement[]) => wait("d1", () => real.DB.batch(l.map((s) => raw.get(s)!))) } as unknown as D1Database;
  const e = new Proxy(real, { get: (t, k) => (k === "BLOBS" ? BLOBS : k === "DB" ? DB : Reflect.get(t, k)) }) as TestEnv;
  return { n, e };
}

const cold = () => {
  resetTargetCache();
  setReleasePubkeyForTests(pem);
  resetSchemaMemo();
};

async function cost(path: string, headers: Record<string, string> = {}) {
  const { n, e } = counted();
  const verify = vi.spyOn(crypto.subtle, "verify");
  const r = await call(path, { headers, as: ADMIN }, e);
  await r.arrayBuffer();
  n.verify = verify.mock.calls.length;
  verify.mockRestore();
  expect(r.status, path).toBe(200);
  return n;
}
/** How many things the request waits for one after another: every call made to last `D` ms. */
async function trips(path: string, headers: Record<string, string> = {}) {
  const D = 60;
  const { e } = counted(D);
  const t = Date.now();
  await (await call(path, { headers, as: ADMIN }, e)).arrayBuffer();
  return Math.floor((Date.now() - t) / D);
}

const LINUX = { "user-agent": "foxsync-agent/0.13.0 (linux; amd64)" };
const WIN = { "user-agent": "foxsync-agent/0.13.0 (windows; amd64)" };
const REQUESTS: [string, string, Record<string, string>][] = [
  ["manifest linux", "/agent/manifest.json", LINUX],
  ["manifest windows", "/agent/manifest.json", WIN],
  ["ui-config", "/app/ui-config.json", {}],
  ["overview", "/app/api/overview", {}],
  ["update-target", "/app/api/admin/update-target", {}],
];

beforeEach(async () => {
  pair = (await crypto.subtle.generateKey({ name: "Ed25519" }, true, ["sign", "verify"])) as CryptoKeyPair;
  const spki = new Uint8Array((await crypto.subtle.exportKey("spki", pair.publicKey)) as ArrayBuffer);
  pem = `-----BEGIN PUBLIC KEY-----\n${b64(spki)}\n-----END PUBLIC KEY-----`;
  setReleasePubkeyForTests(pem);
  const old = (await env.BLOBS.list({ prefix: "agent/" })).objects.map((o) => o.key);
  if (old.length) await env.BLOBS.delete(old);
  for (const v of VERSIONS) await put(`agent/${v}/manifest.json`, manifest(v));
  for (const v of VERSIONS) await put(`agent/${v}/manifest-linux.json`, manifest(v));
  await put("agent/manifest.json", manifest("0.13.0"));
  const account = await ensureAccount(ADMIN, "Alice");
  // an account that has been there a while: its growth is known from its daily points
  const day = Math.floor(Date.now() / 86_400_000);
  for (const d of [day - 2, day - 1]) await env.DB.prepare("INSERT OR IGNORE INTO usage_daily (account_id, day, used_bytes, snapshot_count) VALUES (?1, ?2, 0, 0)").bind(account, d).run();
  cold();
});
afterEach(() => setReleasePubkeyForTests(null));

/** [cold, warm] upper limits of R2 calls, D1 round trips and things waited for one after another. */
const LIMITS: Record<string, [number[], number[]]> = {
  "manifest linux": [[13, 2, 4], [0, 0, 0]],
  "manifest windows": [[13, 2, 4], [0, 0, 0]],
  "ui-config": [[14, 2, 4], [0, 0, 0]],
  overview: [[15, 9, 8], [0, 5, 3]],
  "update-target": [[13, 5, 7], [13, 4, 6]],
};

describe("cost of a request (5 versions published)", () => {
  it("stays within its limits, cold and warm", async () => {
    const rows: string[] = [];
    for (const [name, path, h] of REQUESTS) {
      cold();
      const c = await cost(path, h);
      const w = await cost(path, h);
      cold();
      const ct = await trips(path, h);
      const wt = await trips(path, h);
      rows.push(`${name}: cold r2=${c.r2} d1=${c.d1} sig=${c.verify} trips=${ct} | warm r2=${w.r2} d1=${w.d1} sig=${w.verify} trips=${wt}`);
      const [cl, wl] = LIMITS[name]!;
      [c.r2, c.d1, ct].forEach((v, i) => expect(v, `${name} cold ${rows.at(-1)}`).toBeLessThanOrEqual(cl[i]!));
      [w.r2, w.d1, wt].forEach((v, i) => expect(v, `${name} warm ${rows.at(-1)}`).toBeLessThanOrEqual(wl[i]!));
    }
    console.log(rows.join("\n"));
  });
});

type Instance = () => Promise<{ status: number; version?: string; text: string }>;
const instanceOf = (w: typeof worker): Instance => async () => {
  const r = await w.fetch(new Request(ORIGIN + "/agent/manifest.json", { headers: LINUX }), baseEnv());
  const text = await r.text();
  return { status: r.status, text, version: r.ok ? (JSON.parse(text) as { version: string }).version : undefined };
};

describe("what an instance has checked stays true", () => {
  const a = instanceOf(worker);
  let now = 0;
  const later = (ms: number) => vi.setSystemTime((now += ms));
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["Date"] });
    now = Date.now();
    vi.setSystemTime(now);
  });
  afterEach(() => void vi.useRealTimers());

  it("never serves a changed manifest, and notices the change within 30 s", async () => {
    const before = await a();
    expect(before.version).toBe("0.13.0");
    // both the version's own file and the legacy one, without new signatures
    for (const k of ["agent/0.13.0/manifest.json", "agent/manifest.json"]) await env.BLOBS.put(k, manifest("0.13.0").replace("{}", '{"sha256":"evil"}'));
    expect((await a()).text).toBe(before.text);
    later(31_000);
    const after = await a();
    expect(after.text).not.toContain("evil");
    expect(after.version).toBe("0.12.0"); // the newest plain release that still verifies
  });

  it("drops a removed version within 30 s", async () => {
    await put("agent/manifest.json", manifest("0.12.0"));
    expect((await a()).version).toBe("0.13.0");
    await env.BLOBS.delete(["agent/0.13.0/manifest.json", "agent/0.13.0/manifest.json.sig"]);
    later(31_000);
    expect((await a()).version).toBe("0.12.0");
  });

  it("sees a new version within 30 s, and two instances agree by then", async () => {
    expect((await a()).version).toBe("0.13.0");
    await put("agent/0.14.0/manifest.json", manifest("0.14.0"));
    vi.resetModules();
    const other = await import("../../src/index");
    (await import("../../src/agent")).setReleasePubkeyForTests(pem);
    const b = instanceOf(other.default);
    expect((await b()).version).toBe("0.14.0");
    later(31_000);
    expect((await a()).version).toBe("0.14.0");
    expect((await b()).version).toBe("0.14.0");
  });

  it("fails closed on a signature that does not fit, and remembers no failure", async () => {
    await env.BLOBS.put("agent/manifest.json.sig", await sign("something else"));
    for (const v of VERSIONS) await env.BLOBS.put(`agent/${v}/manifest.json.sig`, await sign("something else"));
    expect((await a()).status).toBe(503);
    await put("agent/manifest.json", manifest("0.13.0"));
    expect((await a()).version).toBe("0.13.0");
  });
});
