// Calls to Cloudflare's API for the login list (DESIGN section 100). The token goes into one request header here and
// nowhere else. What Cloudflare answers is never passed on, only a kind of failure.
import { devBypassEnabled } from "./access";

const TIMEOUT_MS = 15_000;
const API = "https://api.cloudflare.com/client/v4";

export type ListFailure = "token_refused" | "list_not_found" | "refused" | "rate_limited" | "unreachable" | "list_full" | "bad_answer";
export class Failed extends Error {
  constructor(public kind: ListFailure) {
    super(kind);
  }
}

let fetcher: typeof fetch = (i, init) => fetch(i, init);
/** Tests only: a made-up Cloudflare instead of the network (null: the real one again). */
export function setListFetchForTests(f: typeof fetch | null): void {
  fetcher = f ?? ((i, init) => fetch(i, init));
}

/** Cloudflare's address; a made-up server on this machine, for the scenarios only (never where Access protects the site). */
export function apiBase(env: Env): string {
  return devBypassEnabled(env) && /^http:\/\/127\.0\.0\.1:\d+$/.test(env.CF_API_BASE ?? "") ? env.CF_API_BASE! : API;
}

export async function cfCall(token: string, url: string, init: RequestInit = { method: "GET" }): Promise<Record<string, unknown>> {
  let res: Response;
  try {
    res = await fetcher(url, {
      ...init,
      // a redirect would take the token somewhere else
      redirect: "manual",
      signal: AbortSignal.timeout(TIMEOUT_MS),
      headers: { authorization: "Bearer " + token, "content-type": "application/json" },
    });
  } catch {
    throw new Failed("unreachable");
  }
  if (res.status === 401 || res.status === 403) throw new Failed("token_refused");
  if (res.status === 404) throw new Failed("list_not_found");
  if (res.status === 429) throw new Failed("rate_limited");
  if (res.status >= 500 || (res.status >= 300 && res.status < 400)) throw new Failed("unreachable");
  let body: unknown;
  try {
    body = await res.json();
  } catch {
    throw new Failed(res.ok ? "unreachable" : "refused");
  }
  const b = body as Record<string, unknown> | null;
  if (!res.ok || !b || b.success !== true) throw new Failed("refused");
  return b;
}

/**
 * Every address on the list at `url`: lower case -> as it is written there. Anything but the whole list is an error: a
 * short or odd answer must not look like "nobody is on it", or a removal would be forgotten.
 */
export async function readList(token: string, url: string): Promise<Map<string, string>> {
  const out = new Map<string, string>();
  let seen = 0;
  let total = 0;
  for (let page = 1; page <= 10; page++) {
    const b = await cfCall(token, `${url}/items?per_page=1000&page=${page}`);
    const count = (b.result_info as { total_count?: unknown } | undefined)?.total_count;
    if (typeof count !== "number") throw new Failed("bad_answer");
    total = count;
    const items = Array.isArray(b.result) ? (b.result as { value?: unknown }[]) : b.result === null && total === 0 ? [] : null;
    if (items === null) throw new Failed("bad_answer");
    for (const i of items) {
      if (typeof i?.value !== "string") throw new Failed("bad_answer");
      out.set(i.value.trim().toLowerCase(), i.value);
    }
    seen += items.length;
    if (seen >= total || items.length === 0) break;
  }
  if (seen !== total) throw new Failed("bad_answer");
  return out;
}

export const ACCOUNT_RE = /^[0-9a-f]{32}$/i;
export const LIST_RE = /^[0-9a-f]{8}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{12}$/i;

export interface EmailList {
  id: string;
  name: string;
  type: string;
  count: number | null;
}

export function listOf(v: unknown): EmailList {
  const l = v as { id?: unknown; name?: unknown; type?: unknown; count?: unknown } | null;
  if (!l || typeof l.id !== "string" || !LIST_RE.test(l.id) || typeof l.name !== "string" || typeof l.type !== "string") throw new Failed("bad_answer");
  const count = typeof l.count === "number" && Number.isInteger(l.count) && l.count >= 0 ? l.count : null;
  return { id: l.id, name: l.name.slice(0, 200), type: l.type, count };
}

/** The accounts the token can see. Cloudflare documents no permission for this: it may see none. */
export async function accountsOf(env: Env, token: string): Promise<{ id: string; name: string }[]> {
  const b = await cfCall(token, `${apiBase(env)}/accounts?per_page=50`);
  if (!Array.isArray(b.result)) throw new Failed("bad_answer");
  return b.result.map((v: unknown) => {
    const a = v as { id?: unknown; name?: unknown } | null;
    if (!a || typeof a.id !== "string" || !ACCOUNT_RE.test(a.id) || typeof a.name !== "string") throw new Failed("bad_answer");
    return { id: a.id, name: a.name.slice(0, 200) };
  });
}

export async function emailLists(env: Env, token: string, account: string): Promise<EmailList[]> {
  const b = await cfCall(token, `${apiBase(env)}/accounts/${account}/gateway/lists?type=EMAIL`);
  if (b.result === null) return [];
  if (!Array.isArray(b.result)) throw new Failed("bad_answer");
  return b.result.map(listOf).filter((l) => l.type === "EMAIL");
}

/**
 * The end date of the token, as Cloudflare's token check says it: a date, null (it has none), or undefined (not told).
 * A user token and an account token have their own check.
 */
export async function tokenExpiry(env: Env, token: string, account: string): Promise<number | null | undefined> {
  for (const path of ["/user/tokens/verify", `/accounts/${account}/tokens/verify`]) {
    try {
      const r = (await cfCall(token, apiBase(env) + path)).result as { status?: unknown; expires_on?: unknown } | null;
      if (!r || typeof r.status !== "string") continue;
      if (r.expires_on === undefined || r.expires_on === null) return null;
      const at = typeof r.expires_on === "string" ? Date.parse(r.expires_on) : NaN;
      return Number.isFinite(at) ? at : undefined;
    } catch (e) {
      if (!(e instanceof Failed)) throw e;
    }
  }
  return undefined;
}
