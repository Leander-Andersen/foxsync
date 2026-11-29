import policy from "../../policy/default.json";
import { requireAdmin } from "./access";
import { serveAgent } from "./agent";
import { authDevice, revokeDevice } from "./auth";
import {
  adminDecide,
  adminListDevices,
  adminListEnrollments,
  enrollPoll,
  enrollStart,
  tokenExchange,
} from "./enroll";
import { runCron } from "./gc";
import { installScript } from "./install";
import * as O from "./overview";
import * as P from "./profiles";
import { HttpError, json, parseUlid } from "./util";

export { ProfileDO } from "./do";

type Params = Record<string, string>;
interface Route {
  method: string;
  parts: string[];
  scope: "public" | "device" | "admin";
  handler: (c: Ctx) => Promise<Response>;
}
interface Ctx {
  req: Request;
  env: Env;
  url: URL;
  p: Params;
  dev: { id: string; name: string };
}

const routes: Route[] = [];
function add(method: string, pattern: string, scope: Route["scope"], handler: Route["handler"]) {
  routes.push({ method, parts: pattern.split("/").slice(1), scope, handler });
}

// ---- public ----
add("GET", "/install.sh", "public", async (c) => installScript(c.req.url));
add("GET", "/policy", "public", async () => json(policy, 200, { "cache-control": "public, max-age=300" }));
add("POST", "/api/enroll/start", "public", (c) => enrollStart(c.req, c.env));
add("POST", "/api/enroll/poll", "public", (c) => enrollPoll(c.req, c.env));
add("POST", "/api/token", "public", (c) => tokenExchange(c.req, c.env));

// ---- device ----
add("GET", "/api/me", "device", (c) => P.me(c.env, c.dev));
add("GET", "/api/profiles", "device", (c) => P.listProfiles(c.env));
add("POST", "/api/profiles", "device", (c) => P.createProfile(c.req, c.env, c.dev));
add("PATCH", "/api/profiles/:pid", "device", (c) => P.renameProfile(c.req, c.env, c.p.pid!));
add("GET", "/api/profiles/:pid/layers/:layer/head", "device", (c) => P.getHead(c.env, c.p.pid!, c.p.layer!));
add("POST", "/api/profiles/:pid/layers/:layer/commits", "device", (c) =>
  P.commit(c.req, c.env, c.dev, c.p.pid!, c.p.layer!),
);
add("GET", "/api/profiles/:pid/layers/:layer/snapshots", "device", (c) =>
  O.snapshotPage(c.env, c.p.pid!, c.p.layer!, c.url, true),
);
add("PUT", "/api/devices/me/variants", "device", (c) => O.putVariants(c.req, c.env, c.dev));
add("GET", "/api/devices/awaiting-key", "device", (c) => O.awaitingKey(c.env, c.dev));
add("GET", "/api/overview", "device", (c) => O.overview(c.env, false));
add("GET", "/api/snapshots/:sid", "device", (c) => P.getSnapshot(c.env, c.p.sid!));
add("POST", "/api/blobs/check", "device", (c) => P.blobsCheck(c.req, c.env));
add("PUT", "/api/blobs/:id", "device", (c) => P.blobPut(c.req, c.env, c.p.id!));
add("GET", "/api/blobs/:id", "device", (c) => P.blobGet(c.env, c.p.id!));
add("POST", "/api/devices/:did/wrapped-key", "device", (c) => P.setWrappedKey(c.req, c.env, c.dev, c.p.did!));

// ---- admin (Cloudflare Access) ----
add("GET", "/api/admin/enrollments", "admin", (c) => adminListEnrollments(c.env));
add("POST", "/api/admin/enrollments/:code/approve", "admin", (c) => adminDecide(c.env, c.p.code!, true));
add("POST", "/api/admin/enrollments/:code/deny", "admin", (c) => adminDecide(c.env, c.p.code!, false));
add("GET", "/api/admin/devices", "admin", (c) => adminListDevices(c.env));
add("DELETE", "/api/admin/devices/:did", "admin", async (c) => {
  parseUlid(c.p.did);
  const ok = await revokeDevice(c.env, c.p.did!);
  if (!ok) throw new HttpError(404, "device_not_found");
  return json({ ok: true });
});
add("GET", "/api/admin/overview", "admin", (c) => O.overview(c.env, true));
add("GET", "/api/admin/profiles/:pid/layers/:layer/snapshots", "admin", (c) =>
  O.snapshotPage(c.env, c.p.pid!, c.p.layer!, c.url, false),
);
add("GET", "/api/admin/profiles", "admin", (c) => P.listProfiles(c.env, true));
add("PATCH", "/api/admin/profiles/:pid", "admin", (c) => P.adminPatchProfile(c.req, c.env, c.p.pid!));
add("POST", "/api/admin/profiles/:pid/layers/:layer/head", "admin", (c) =>
  P.adminSetHead(c.req, c.env, c.p.pid!, c.p.layer!),
);

function matchRoute(method: string, path: string): { route?: Route; p: Params; pathExists: boolean } {
  const segs = path.split("/").slice(1);
  let pathExists = false;
  for (const r of routes) {
    if (r.parts.length !== segs.length) continue;
    const p: Params = {};
    let ok = true;
    for (let i = 0; i < segs.length; i++) {
      const pp = r.parts[i]!;
      if (pp.startsWith(":")) {
        if (segs[i] === "") {
          ok = false;
          break;
        }
        try {
          p[pp.slice(1)] = decodeURIComponent(segs[i]!);
        } catch {
          ok = false;
          break;
        }
      } else if (pp !== segs[i]) {
        ok = false;
        break;
      }
    }
    if (!ok) continue;
    pathExists = true;
    if (r.method === method) return { route: r, p, pathExists };
  }
  return { p: {}, pathExists };
}

/** Admin state changes ride on the Access cookie, so reject cross-site requests. */
function csrfCheck(req: Request): void {
  const site = req.headers.get("sec-fetch-site");
  if (site && site !== "same-origin" && site !== "none") throw new HttpError(403, "cross_site_blocked");
  const origin = req.headers.get("origin");
  if (origin && origin !== new URL(req.url).origin) throw new HttpError(403, "cross_site_blocked");
}

async function serveApp(c: { req: Request; env: Env; url: URL }): Promise<Response> {
  const rest = c.url.pathname.slice("/app".length);
  if (rest === "") return Response.redirect(`${c.url.origin}/app/`, 308);
  if (rest === "/ui-config.json") {
    return json({ mode: "remote", origin: c.url.origin }, 200, { "cache-control": "no-store" });
  }
  const u = new URL(c.url);
  u.pathname = rest;
  return c.env.ASSETS.fetch(new Request(u, { method: c.req.method, headers: c.req.headers }));
}

async function route(req: Request, env: Env): Promise<Response> {
  const url = new URL(req.url);
  const path = url.pathname;

  if (path === "/app" || path.startsWith("/app/")) {
    await requireAdmin(req, env);
    if (req.method !== "GET" && req.method !== "HEAD") throw new HttpError(405, "method_not_allowed");
    return serveApp({ req, env, url });
  }
  if (path.startsWith("/agent/")) {
    if (req.method !== "GET") throw new HttpError(405, "method_not_allowed");
    return serveAgent(env, path);
  }
  if (path === "/") return Response.redirect(`${url.origin}/app/`, 302);

  const { route: r, p, pathExists } = matchRoute(req.method, path);
  if (!r) throw new HttpError(pathExists ? 405 : 404, pathExists ? "method_not_allowed" : "not_found");

  let dev = { id: "", name: "" };
  if (r.scope === "device") dev = await authDevice(req, env);
  else if (r.scope === "admin") {
    await requireAdmin(req, env);
    if (req.method !== "GET") csrfCheck(req);
  }
  return r.handler({ req, env, url, p, dev });
}

function finish(res: Response, isApi: boolean): Response {
  const out = new Response(res.body, res);
  out.headers.set("x-content-type-options", "nosniff");
  out.headers.set("referrer-policy", "no-referrer");
  if (isApi && !out.headers.has("cache-control")) out.headers.set("cache-control", "no-store");
  return out;
}

export default {
  async fetch(req: Request, env: Env): Promise<Response> {
    const isApi = new URL(req.url).pathname.startsWith("/api/");
    try {
      return finish(await route(req, env), isApi);
    } catch (e) {
      if (e instanceof HttpError) {
        const headers: Record<string, string> = {};
        if (e.status === 401 && !new URL(req.url).pathname.startsWith("/api/admin")) headers["www-authenticate"] = "Bearer";
        return finish(json({ error: e.code, ...e.extra }, e.status, headers), true);
      }
      // never log request content or tokens, only the error class
      console.error("unhandled", e instanceof Error ? e.name + ": " + e.message.slice(0, 200) : typeof e);
      return finish(json({ error: "internal" }, 500), true);
    }
  },

  async scheduled(_controller: ScheduledController, env: Env, ctx: ExecutionContext): Promise<void> {
    ctx.waitUntil(runCron(env));
  },
} satisfies ExportedHandler<Env>;
