import policy from "../../policy/default.json";
import policySig from "../../policy/default.json.sig";
import { verifyAccess } from "./access";
import * as Adm from "./admin";
import { publishedVersion, serveAgent } from "./agent";
import * as B from "./bundle";
import { diagRoutes } from "./diag/routes";
import { cleanup as diagCleanup } from "./diag/store";
import { authDevice, requireAccount, requireAdminUser, resolveUser, type AccountInfo, type DeviceCtx, type UserCtx } from "./auth";
import { adminListEnrollments, enrollPoll, enrollStart, tokenExchange, userDecide, userPreview } from "./enroll";
import { runCron } from "./gc";
import { reconcileQuotas } from "./quota";
import * as R from "./retentionAdmin";
import { backfillUsageDaily, recordUsageDaily } from "./usageDaily";
import { ensureSchema } from "./schema";
import { installScript, releasePubkeyFor } from "./install";
import { doctorPowerShell, doctorShell } from "./doctor";
import { installPowerShell } from "./installps";
import * as K from "./keys";
import * as T from "./target";
import * as O from "./overview";
import * as P from "./profiles";
import * as Purge from "./purge";
import * as Over from "./startover";
import * as S from "./syncctl";
import * as U from "./users";
import { APP_CSP, HttpError, PLAIN_CSP, json, readJson, step } from "./util";

export { ProfileDO } from "./do";

type Params = Record<string, string>;
/**
 * public:  no auth (rate limited or signed content)
 * device:  bearer token -> device -> account
 * session: Access JWT, any identity (also people without an account)
 * user:    Access JWT + an enabled account
 * admin:   Access JWT + global admin
 */
interface Route {
  method: string;
  parts: string[];
  scope: "public" | "device" | "session" | "user" | "admin";
  handler: (c: Ctx) => Promise<Response>;
}
interface Ctx {
  req: Request;
  env: Env;
  url: URL;
  p: Params;
  dev: DeviceCtx;
  /** to go on working after the answer */
  ctx?: ExecutionContext;
  user: UserCtx;
  acc: AccountInfo;
}

const routes: Route[] = [];
function add(method: string, pattern: string, scope: Route["scope"], handler: Route["handler"]) {
  routes.push({ method, parts: pattern.split("/").slice(1), scope, handler });
}

// ---- public ----
add("GET", "/install.sh", "public", async (c) => installScript(c.req.url, releasePubkeyFor(c.env)));
add("GET", "/install.ps1", "public", async (c) => installPowerShell(c.req.url, releasePubkeyFor(c.env)));
add("GET", "/doctor.sh", "public", async () => doctorShell());
add("GET", "/doctor.ps1", "public", async () => doctorPowerShell());
// The policy is signed with the release key: the body is exactly JSON.stringify(policy/default.json) and the detached
// signature over those bytes (policy/default.json.sig, written by agent/scripts/release.sh) rides in a header, so old
// agents still parse the same body. POLICY_SIG (a Worker variable) replaces the file for the local e2e runs.
add("GET", "/policy", "public", async (c) => {
  const sig = (c.env.POLICY_SIG ?? policySig).trim();
  const h: Record<string, string> = { "cache-control": "public, max-age=300" };
  if (/^[A-Za-z0-9+/=]{80,120}$/.test(sig)) h["x-foxsync-policy-sig"] = sig;
  return json(policy, 200, h);
});
add("POST", "/api/enroll/start", "public", (c) => enrollStart(c.req, c.env));
add("POST", "/api/enroll/poll", "public", (c) => enrollPoll(c.req, c.env));
add("POST", "/api/token", "public", (c) => tokenExchange(c.req, c.env));

// ---- device (bearer token; everything inside the device's account) ----
add("GET", "/api/me", "device", (c) => K.me(c.env, c.dev, c.ctx, c.url.searchParams.get("held"), c.url.searchParams.has("more")));
add("POST", "/api/keys", "device", (c) => K.createFirstKey(c.req, c.env, c.dev));
add("POST", "/api/keys/:kid/verifier", "device", (c) => K.setKeyVerifier(c.req, c.env, c.dev, c.p.kid!));
add("POST", "/api/keys/:kid/endorsements", "device", (c) => K.putEndorsement(c.req, c.env, c.dev, c.p.kid!));
add("POST", "/api/keys/:kid/self", "device", (c) => K.selfRegisterKey(c.req, c.env, c.dev, c.p.kid!));
add("POST", "/api/devices/:did/keys", "device", (c) => K.shareKey(c.req, c.env, c.dev, c.p.did!));
add("GET", "/api/profiles", "device", (c) => P.listProfiles(c.env, c.dev.accountId, false, c.dev.agentVersion ?? null));
add("GET", "/api/profiles/deleted", "device", (c) => Purge.deletedForDevice(c.env, c.dev.accountId));
add("POST", "/api/profiles", "device", (c) => P.createProfile(c.req, c.env, c.dev));
add("PATCH", "/api/profiles/:pid", "device", (c) => P.renameProfile(c.req, c.env, c.dev.accountId, c.p.pid!));
add("GET", "/api/profiles/:pid/layers/:layer/head", "device", (c) => P.getHead(c.env, c.dev.accountId, c.p.pid!, c.p.layer!));
add("POST", "/api/profiles/:pid/layers/:layer/commits", "device", (c) =>
  P.commit(c.req, c.env, c.dev, c.p.pid!, c.p.layer!),
);
add("GET", "/api/profiles/:pid/layers/:layer/snapshots", "device", (c) =>
  O.snapshotPage(c.env, c.dev.accountId, c.p.pid!, c.p.layer!, c.url, true),
);
add("DELETE", "/api/devices/me", "device", (c) => U.leave(c.env, c.dev));
add("PUT", "/api/devices/me/variants", "device", (c) => O.putVariants(c.req, c.env, c.dev));
add("PUT", "/api/bases", "device", (c) => O.putBases(c.req, c.env, c.dev));
add("GET", "/api/sync-config", "device", (c) => S.deviceConfig(c.env, c.dev));
add("POST", "/api/sync-request", "device", (c) => S.deviceSyncRequest(c.env, c.dev));
add("POST", "/api/devices/me/synced", "device", (c) => S.deviceSynced(c.req, c.env, c.dev));
add("GET", "/api/settings", "device", (c) => S.getSettings(c.env, c.dev.accountId));
add("PUT", "/api/settings", "device", (c) => S.devicePutSettings(c.req, c.env, c.dev));
add("GET", "/api/devices/awaiting-key", "device", (c) => O.awaitingKey(c.env, c.dev));
add("GET", "/api/overview", "device", (c) => O.overview(c.env, c.dev.accountId, false, c.dev.agentVersion ?? null));
add("GET", "/api/snapshots/:sid", "device", (c) => P.getSnapshot(c.env, c.dev.accountId, c.p.sid!));
add("POST", "/api/blobs/check", "device", (c) => P.blobsCheck(c.req, c.env, c.dev.accountId));
// many blobs per request (frames, see bundle.ts)
add("POST", "/api/blobs/get", "device", (c) => B.bundleGet(c.req, c.env, c.dev.accountId));
add("POST", "/api/blobs/put", "device", (c) => B.bundlePut(c.req, c.env, c.dev.accountId));
add("PUT", "/api/blobs/:id", "device", (c) => P.blobPut(c.req, c.env, c.dev.accountId, c.p.id!));
add("GET", "/api/blobs/:id", "device", (c) => P.blobGet(c.env, c.dev.accountId, c.p.id!));
// the CLI's way to the update control (the web app's admin routes below); devices of an administrator's account only
add("GET", "/api/admin/update-target", "device", async (c) => {
  await T.requireAdminDevice(c.env, c.dev);
  return T.getTargetOverview(c.env);
});
add("PUT", "/api/admin/update-target", "device", async (c) => T.putTarget(c.req, c.env, "device:" + (await T.requireAdminDevice(c.env, c.dev))));
add("DELETE", "/api/admin/update-target", "device", async (c) => T.clearTarget(c.env, "device:" + (await T.requireAdminDevice(c.env, c.dev))));
add("PUT", "/api/admin/update-channel", "device", async (c) => T.putServerChannel(c.req, c.env, "device:" + (await T.requireAdminDevice(c.env, c.dev))));

// ---- browser, any Access identity ----
add("GET", "/app/api/session", "session", async (c) => U.session(c.user));
add("POST", "/app/api/signup", "session", (c) => U.signup(c.env, c.user));

// ---- browser, own account ----
add("PATCH", "/app/api/account", "user", (c) => U.renameAccount(c.req, c.env, c.user, c.acc.id));
add("POST", "/app/api/sync-request", "user", (c) => S.userSyncRequest(c.env, c.user, c.acc.id));
add("GET", "/app/api/settings", "user", (c) => S.getSettings(c.env, c.acc.id));
add("PUT", "/app/api/settings", "user", (c) => S.userPutSettings(c.req, c.env, c.user, c.acc.id));
add("GET", "/app/api/overview", "user", (c) => O.overview(c.env, c.acc.id, true));
add("GET", "/app/api/profiles", "user", (c) => P.listProfiles(c.env, c.acc.id, true));
add("PATCH", "/app/api/profiles/:pid", "user", (c) => P.userPatchProfile(c.req, c.env, c.acc.id, c.p.pid!, c.user.email));
add("GET", "/app/api/profiles/:pid/layers/:layer/snapshots", "user", (c) =>
  O.snapshotPage(c.env, c.acc.id, c.p.pid!, c.p.layer!, c.url, false),
);
add("POST", "/app/api/profiles/:pid/layers/:layer/head", "user", (c) =>
  P.userSetHead(c.req, c.env, c.acc.id, c.p.pid!, c.p.layer!, c.user.email),
);
add("GET", "/app/api/keys/pending-verifiers", "user", (c) => K.listPendingVerifiers(c.env, c.acc.id));
add("POST", "/app/api/keys/:kid/verifier/accept", "user", (c) => K.acceptKeyVerifier(c.req, c.env, c.user.email, c.acc.id, c.p.kid!));
add("GET", "/app/api/devices", "user", (c) => U.listDevices(c.env, c.acc.id));
add("DELETE", "/app/api/devices/:did", "user", (c) => U.revokeOwnDevice(c.env, c.user, c.acc.id, c.p.did!));
add("POST", "/app/api/enrollments/approve", "user", async (c) =>
  userDecide(c.env, c.acc.id, c.user.email, userCode(await readJson(c.req)), true),
);
add("POST", "/app/api/enrollments/preview", "user", async (c) =>
  userPreview(c.env, c.acc.id, c.user.email, userCode(await readJson(c.req))),
);
add("POST", "/app/api/enrollments/deny", "user", async (c) =>
  userDecide(c.env, c.acc.id, c.user.email, userCode(await readJson(c.req)), false),
);

// ---- browser, own account: removing for good and starting over (DESIGN section 93) ----
add("GET", "/app/api/deleted-profiles", "user", (c) => Purge.deletedWithDates(c.env, c.acc.id));
add("DELETE", "/app/api/profiles/:pid", "user", (c) => Purge.deleteNow(c.env, c.acc.id, c.p.pid!, c.user.email));
add("GET", "/app/api/start-over", "user", (c) => Over.startOverStatus(c.env, c.acc.id));
add("POST", "/app/api/start-over", "user", (c) => Over.startOver(c.req, c.env, c.acc.id, c.user.email));

// ---- browser, global admin ----
const A = "/app/api/admin";
add("GET", `${A}/accounts`, "admin", (c) => Adm.listAccounts(c.env));
add("GET", `${A}/accounts/:id`, "admin", (c) => Adm.getAccount(c.env, c.p.id!));
add("POST", `${A}/accounts/:id/disable`, "admin", (c) => Adm.setDisabled(c.env, c.user, c.p.id!, true));
add("POST", `${A}/accounts/:id/enable`, "admin", (c) => Adm.setDisabled(c.env, c.user, c.p.id!, false));
add("POST", `${A}/accounts/:id/identities`, "admin", (c) => Adm.attachIdentity(c.req, c.env, c.user, c.p.id!));
add("DELETE", `${A}/accounts/:id/identities/:email`, "admin", (c) => Adm.detachIdentity(c.env, c.user, c.p.id!, c.p.email!));
add("PUT", `${A}/accounts/:id/quota`, "admin", (c) => Adm.setQuota(c.req, c.env, c.user, c.p.id!));
add("POST", `${A}/accounts/:id/cleanup`, "admin", (c) => R.cleanupAccount(c.env, c.user, c.p.id!));
add("POST", `${A}/accounts/:id/keys/:kid/verifier/reset`, "admin", (c) => K.resetKeyVerifier(c.req, c.env, c.user.email, c.p.id!, c.p.kid!));
add("GET", `${A}/retention`, "admin", (c) => R.getRetention(c.env));
add("PUT", `${A}/retention`, "admin", (c) => R.putRetention(c.req, c.env, c.user));
add("POST", `${A}/retention/preview`, "admin", (c) => R.previewRetention(c.req, c.env));
add("POST", `${A}/accounts/:id/merge`, "admin", (c) => Adm.mergeAccounts(c.req, c.env, c.user, c.p.id!));
add("GET", `${A}/signups`, "admin", (c) => Adm.listSignups(c.env, c.url));
add("POST", `${A}/signups/:email/approve`, "admin", (c) => Adm.approveSignup(c.req, c.env, c.user, c.p.email!));
add("POST", `${A}/signups/:email/deny`, "admin", (c) => Adm.denySignup(c.env, c.user, c.p.email!));
add("GET", `${A}/admins`, "admin", (c) => Adm.listAdmins(c.env));
add("POST", `${A}/admins`, "admin", (c) => Adm.addAdmin(c.req, c.env, c.user));
add("DELETE", `${A}/admins/:email`, "admin", (c) => Adm.removeAdmin(c.env, c.user, c.p.email!));
add("GET", `${A}/enrollments`, "admin", (c) => adminListEnrollments(c.env));
add("DELETE", `${A}/devices/:did`, "admin", (c) => Adm.adminRevokeDevice(c.env, c.user, c.p.did!));
add("GET", `${A}/update-target`, "admin", (c) => T.getTargetOverview(c.env));
add("PUT", `${A}/update-target`, "admin", (c) => T.putTarget(c.req, c.env, c.user.email));
add("DELETE", `${A}/update-target`, "admin", (c) => T.clearTarget(c.env, c.user.email));
add("PUT", `${A}/update-channel`, "admin", (c) => T.putServerChannel(c.req, c.env, c.user.email));
add("PUT", `${A}/min-main-version`, "admin", (c) => T.putMinMain(c.req, c.env, c.user.email));
add("PUT", `${A}/accounts/:id/update-channel`, "admin", (c) => Adm.setAccountChannel(c.req, c.env, c.user, c.p.id!));
add("GET", `${A}/audit`, "admin", (c) => Adm.auditPage(c.env, c.url));

diagRoutes(add); // the diagnostics module (DESIGN section 101); 404 without the DIAG_DB binding

function userCode(body: Record<string, unknown>): string {
  if (typeof body.user_code !== "string") throw new HttpError(400, "invalid_user_code");
  return body.user_code;
}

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

/**
 * Browser API mutations ride on the ambient Access cookie. Require a JSON content type (a cross-site form
 * cannot send one without a CORS preflight, which this Worker never grants) AND a positive same-origin signal.
 */
function csrfCheck(req: Request): void {
  const site = req.headers.get("sec-fetch-site");
  if (site && site !== "same-origin") throw new HttpError(403, "cross_site_blocked");
  const origin = req.headers.get("origin");
  if (origin && origin !== new URL(req.url).origin) throw new HttpError(403, "cross_site_blocked");
  if (site !== "same-origin" && origin === null) throw new HttpError(403, "cross_site_blocked");
  if (!/^application\/json\s*(;|$)/i.test(req.headers.get("content-type") ?? "")) throw new HttpError(415, "unsupported_media_type");
}

async function serveApp(c: { req: Request; env: Env; url: URL }): Promise<Response> {
  const rest = c.url.pathname.slice("/app".length);
  if (rest === "") return Response.redirect(`${c.url.origin}/app/`, 308);
  if (rest === "/ui-config.json") {
    // what the computers are given (sidebar): the main and beta versions, or the administrator's lock
    let rel: { main: string | null; beta: string | null; locked: string | null; server_channel?: string } = { main: null, beta: null, locked: null };
    try {
      await ensureSchema(c.env);
      const t = await T.effectiveTarget(c.env);
      rel = { main: t.main_version, beta: t.beta_version, server_channel: t.server_channel, locked: t.source === "set" ? t.version : null };
    } catch {
      /* no D1: the sidebar shows the published release only */
    }
    return json({ mode: "remote", origin: c.url.origin, version: await publishedVersion(c.env), diag: !!c.env.DIAG_DB, ...rel }, 200, { "cache-control": "no-store" });
  }
  const u = new URL(c.url);
  u.pathname = rest;
  return c.env.ASSETS.fetch(new Request(u, { method: c.req.method, headers: c.req.headers }));
}

async function route(req: Request, env: Env, ctx?: ExecutionContext): Promise<Response> {
  const url = new URL(req.url);
  const path = url.pathname;

  if (path === "/app" || path.startsWith("/app/")) {
    const isApi = path.startsWith("/app/api/");
    if (!isApi) {
      await verifyAccess(req, env);
      if (req.method !== "GET" && req.method !== "HEAD") throw new HttpError(405, "method_not_allowed");
      return serveApp({ req, env, url });
    }
  }
  if (path.startsWith("/agent/")) {
    if (req.method !== "GET") throw new HttpError(405, "method_not_allowed");
    return serveAgent(env, path, req.headers.get("user-agent"), T.manifestChannel(req.headers.get("x-foxsync-channel"), req.headers.get("user-agent")));
  }
  if (path === "/") return Response.redirect(`${url.origin}/app/`, 302);
  // everything below may touch D1 (only the static install and doctor scripts and the policy do not)
  if (path !== "/install.sh" && path !== "/install.ps1" && path !== "/doctor.sh" && path !== "/doctor.ps1" && path !== "/policy") await ensureSchema(env);

  const { route: r, p, pathExists } = matchRoute(req.method, path);
  const browser = path.startsWith("/app/api/");
  if (browser) {
    // Access first, so an unauthenticated caller learns nothing about which routes exist.
    const user = await resolveUser(req, env);
    if (!r) throw new HttpError(pathExists ? 405 : 404, pathExists ? "method_not_allowed" : "not_found");
    if (req.method !== "GET" && req.method !== "HEAD") csrfCheck(req);
    let acc = null as unknown as AccountInfo;
    if (r.scope === "user") acc = requireAccount(user);
    else if (r.scope === "admin") requireAdminUser(user);
    return r.handler({ req, env, url, p, dev: null as unknown as DeviceCtx, user, acc });
  }
  if (!r) throw new HttpError(pathExists ? 405 : 404, pathExists ? "method_not_allowed" : "not_found");
  if (r.scope !== "public" && r.scope !== "device") throw new HttpError(404, "not_found");
  let dev = null as unknown as DeviceCtx;
  if (r.scope === "device") dev = await authDevice(req, env, ctx);
  const res = await r.handler({ req, env, url, p, dev, ctx, user: null as unknown as UserCtx, acc: null as unknown as AccountInfo });
  // every device response says which version the administrator wants this computer to run (DESIGN section 49)
  return r.scope === "device" ? T.withTargetHeaders(env, res, undefined, T.deviceChannel(dev.updateChannel, req.headers.get("user-agent")), true) : res;
}

function finish(res: Response, isApi: boolean, pathname = ""): Response {
  const out = new Response(res.body, res);
  // Cloudflare's edge always adds a Date header; the local dev server (workerd) does not. The agents compare it with their own
  // clock (foxsync doctor), so the answer carries one either way.
  if (!out.headers.has("date")) out.headers.set("date", new Date().toUTCString());
  out.headers.set("x-content-type-options", "nosniff");
  out.headers.set("referrer-policy", "no-referrer");
  out.headers.set("x-frame-options", "DENY");
  const isApp = (pathname === "/app" || pathname.startsWith("/app/")) && !pathname.startsWith("/app/api/");
  out.headers.set("content-security-policy", isApp ? APP_CSP : PLAIN_CSP);
  if (isApi && !out.headers.has("cache-control")) out.headers.set("cache-control", "no-store");
  return out;
}

export default {
  async fetch(req: Request, env: Env, ctx?: ExecutionContext): Promise<Response> {
    const pn = new URL(req.url).pathname;
    const isApi = pn.startsWith("/api/") || pn.startsWith("/app/api/");
    try {
      return finish(await route(req, env, ctx), isApi, pn);
    } catch (e) {
      if (e instanceof HttpError) {
        const headers: Record<string, string> = {};
        if (e.status === 401 && new URL(req.url).pathname.startsWith("/api/")) headers["www-authenticate"] = "Bearer";
        return finish(json({ error: e.code, ...e.extra }, e.status, headers), true, pn);
      }
      // never log request content or tokens, only the error class
      console.error("unhandled", e instanceof Error ? e.name + ": " + e.message.slice(0, 200) : typeof e);
      return finish(json({ error: "internal" }, 500), true, pn);
    }
  },

  async scheduled(_controller: ScheduledController, env: Env, ctx: ExecutionContext): Promise<void> {
    ctx.waitUntil(ensureSchema(env).then(async () => {
      await step("reconcileQuotas", () => reconcileQuotas(env), undefined); // before pruning: the admin numbers start from the true counts
      await step("runCron", () => runCron(env), null);
      await step("diagCleanup", () => diagCleanup(env), undefined);
      await step("reconcileQuotas", () => reconcileQuotas(env), undefined); // after the GC pass: corrects accounts.used_bytes (0.8.0 storage quota)
      await step("backfillUsageDaily", () => backfillUsageDaily(env, Date.now()), 0); // once
      await step("recordUsageDaily", () => recordUsageDaily(env, Date.now()), undefined); // today's point of the usage graph (0.9.0)
    }));
  },
} satisfies ExportedHandler<Env>;
