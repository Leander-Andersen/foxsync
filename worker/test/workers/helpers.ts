import { env } from "cloudflare:workers";
import worker from "../../src/index";

export const ORIGIN = "https://example.com";
export const PUBKEY = "age1" + "q".repeat(58);

export type TestEnv = Cloudflare.Env;
export function baseEnv(): TestEnv {
  return env as unknown as TestEnv;
}
/** Env with some vars overridden (bindings kept). */
export function withVars(vars: Partial<Record<"ACCESS_TEAM_DOMAIN" | "ACCESS_AUD" | "DEV_BYPASS_ACCESS", string>>): TestEnv {
  const e = baseEnv();
  return new Proxy(e, {
    get: (t, k) => (k in vars ? (vars as Record<string | symbol, unknown>)[k] : Reflect.get(t, k)),
  });
}

export function call(
  path: string,
  init: RequestInit & { json?: unknown; token?: string; headers?: Record<string, string> } = {},
  e: TestEnv = baseEnv(),
): Promise<Response> {
  const headers: Record<string, string> = { ...(init.headers ?? {}) };
  let body = init.body;
  if (init.json !== undefined) {
    headers["content-type"] = "application/json";
    body = JSON.stringify(init.json);
  }
  if (init.token) headers.authorization = `Bearer ${init.token}`;
  const { json: _j, token: _t, headers: _h, ...rest } = init;
  return worker.fetch(new Request(ORIGIN + path, { ...rest, headers, body }), e);
}

export async function jsonOf<T = any>(r: Response): Promise<T> {
  return (await r.json()) as T;
}

export interface Dev {
  deviceId: string;
  access: string;
  refresh: string;
}

let n = 0;
export async function enrollDevice(name = `dev-${++n}`): Promise<Dev> {
  const start = await jsonOf(await call("/api/enroll/start", { method: "POST", json: { name, pubkey: PUBKEY } }));
  const ap = await call(`/api/admin/enrollments/${start.user_code}/approve`, { method: "POST" });
  if (ap.status !== 200) throw new Error("approve failed " + ap.status);
  const polled = await jsonOf(await call("/api/enroll/poll", { method: "POST", json: { device_code: start.device_code } }));
  const tok = await jsonOf(await call("/api/token", { method: "POST", json: { refresh_token: polled.refresh_token } }));
  return { deviceId: polled.device_id, access: tok.access_token, refresh: tok.refresh_token };
}

export function randHex(bytes = 32): string {
  return [...crypto.getRandomValues(new Uint8Array(bytes))].map((b) => b.toString(16).padStart(2, "0")).join("");
}

export async function putBlob(dev: Dev, data = crypto.getRandomValues(new Uint8Array(64)), id = randHex()): Promise<string> {
  const r = await call(`/api/blobs/${id}`, { method: "PUT", token: dev.access, body: data });
  if (r.status !== 200 && r.status !== 201) throw new Error("blob put failed " + r.status);
  return id;
}

export async function newProfile(dev: Dev, name = "p"): Promise<string> {
  const r = await call("/api/profiles", { method: "POST", token: dev.access, json: { name } });
  return (await jsonOf(r)).id;
}
