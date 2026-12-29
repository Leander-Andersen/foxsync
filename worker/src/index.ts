import policy from "../../policy/default.json";
import policySig from "../../policy/default.json.sig";
import { flushUsage, metered, newTally, record, tallyOf } from "./meter";
import { usageNightly } from "./costs";
import { verifyAccess } from "./access";
import { publishedVersion, serveAgent } from "./agent";
import * as Health from "./health";
import * as B from "./bundle";
import { cleanup as diagCleanup } from "./diag/store";
import { authDevice, requireAccount, requireAdminUser, resolveUser, type AccountInfo, type DeviceCtx, type UserCtx } from "./auth";
import { enrollPoll, enrollStart, tokenExchange, userDecide, userPreview } from "./enroll";
import { runCron } from "./gc";
import { reconcileQuotas } from "./quota";
import { backfillUsageDaily, recordUsageDaily } from "./usageDaily";
import { ensureSchema } from "./schema";
import { installScript, releasePubkeyFor } from "./install";
import { doctorPowerShell, doctorShell } from "./doctor";
import { installPowerShell } from "./installps";
import { serveSetup } from "./setupFiles";
import { JOBS_CRON, runJobs } from "./jobs";
import * as K from "./keys";
import { register as accountRoutes } from "./routes/accounts";
import { register as auditRoutes } from "./routes/audit";
import { register as backupRoutes } from "./routes/backup";
import { register as costRoutes } from "./routes/costs";
import { register as deletionRoutes } from "./routes/deletion";
import { register as deviceRoutes } from "./routes/devices";
import { register as diagRoutes } from "./routes/diag";
import { register as inviteRoutes } from "./routes/invites";
import { register as mailRoutes } from "./routes/mail";
import { register as privacyRoutes } from "./routes/privacy";
import { register as reportRoutes } from "./routes/reports";
import { PAGE_CSP, page as privacyPage } from "./privacy";
import type { Add, Params, Route } from "./routes/types";
import * as T from "./target";
import * as O from "./overview";
import * as P from "./profiles";
import * as Purge from "./purge";
import * as Over from "./startover";
import * as S from "./syncctl";
import * as U from "./users";
import { APP_CSP, HttpError, PLAIN_CSP, json, readBody, readJson, step } from "./util";

export { ProfileDO } from "./do";

const routes: Route[] = [];
const add: Add = (method, pattern, scope, handler) => {
  routes.push({ method, parts: pattern.split("/").slice(1), scope, handler });
};

// ---- public ----
add("GET", "/install.sh", "public", async (c) => installScript(c.req.url, releasePubkeyFor(c.env)));
add("GET", "/install.ps1", "public", async (c) => installPowerShell(c.req.url));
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
add("PATCH", "/api/devices/:did", "device", (c) => U.renameDevice(c.req, c.env, "device:" + c.dev.id, c.dev.accountId, c.p.did!));
add("PUT", "/api/devices/me/variants", "device", (c) => O.putVariants(c.req, c.env, c.dev));
add("PUT", "/api/devices/me/health", "device", (c) => Health.putHealth(c.req, c.env, c.dev));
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

// ---- browser, any Access identity ----
add("GET", "/app/api/session", "session", (c) => U.session(c.env, c.user));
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
add("PATCH", "/app/api/devices/:did", "user", (c) => U.renameDevice(c.req, c.env, c.user.email, c.acc.id, c.p.did!));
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

// ---- administration: the website (/app/api/admin/...) and the CLI (/api/admin/..., administrators' computers only) ----
accountRoutes(add);
deletionRoutes(add);
backupRoutes(add);
deviceRoutes(add);
auditRoutes(add);
mailRoutes(add);
inviteRoutes(add);
privacyRoutes(add);
reportRoutes(add);
costRoutes(add);
diagRoutes(add);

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
    let rel: { main: string | null; beta: string | null; locked: string | null; server_channel?: string; windows?: { main: string | null; beta: string | null }; linux_only?: string[] } = { main: null, beta: null, locked: null };
    try {
      await ensureSchema(c.env);
      const t = await T.effectiveTarget(c.env);
      rel = { main: t.main_version, beta: t.beta_version, server_channel: t.server_channel, locked: t.source === "set" ? t.version : null };
      const linuxOnly = (await T.availableVersions(c.env)).versions.filter((v) => !v.windows).map((v) => v.version);
      if (linuxOnly.length) {
        const w = await T.effectiveTarget(c.env, null, "windows");
        rel = { ...rel, linux_only: linuxOnly, windows: { main: w.main_version, beta: w.beta_version } };
      }
    } catch {
      /* no D1: the sidebar shows the published release only */
    }
    return json({ mode: "remote", origin: c.url.origin, version: await publishedVersion(c.env), diag: !!c.env.DIAG_DB, ...rel }, 200, { "cache-control": "no-store" });
  }
  const u = new URL(c.url);
  u.pathname = rest;
  return c.env.ASSETS.fetch(new Request(u, { method: c.req.method, headers: c.req.headers }));
}

/** No route of the website takes more than this (each has its own, lower limit). */
const MAX_APP_BODY = 256 * 1024;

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
  // installers for a person's browser (DESIGN section 102.6): below /agent/, so no login, like the programs themselves
  if (path.startsWith("/agent/setup/")) {
    if (req.method !== "GET" && req.method !== "HEAD") throw new HttpError(405, "method_not_allowed");
    return serveSetup(env, req);
  }
  if (path.startsWith("/agent/")) {
    if (req.method !== "GET") throw new HttpError(405, "method_not_allowed");
    return serveAgent(env, path, req.headers.get("user-agent"), T.manifestChannel(req.headers.get("x-foxsync-channel"), req.headers.get("user-agent")));
  }
  if (path === "/") return Response.redirect(`${url.origin}/app/`, 302);
  // everything below may touch D1 (only the static install and doctor scripts and the policy do not)
  if (path !== "/install.sh" && path !== "/install.ps1" && path !== "/doctor.sh" && path !== "/doctor.ps1" && path !== "/policy") await ensureSchema(env);

  // the privacy notice: anybody may read it, without a sign-in (design section 113)
  if (path === "/privacy") {
    if (req.method !== "GET" && req.method !== "HEAD") throw new HttpError(405, "method_not_allowed");
    return privacyPage(env);
  }

  const { route: r, p, pathExists } = matchRoute(req.method, path);
  const browser = path.startsWith("/app/api/");
  if (browser) {
    // Access first, so an unauthenticated caller learns nothing about which routes exist.
    let user = await resolveUser(req, env);
    if (!r) throw new HttpError(pathExists ? 405 : 404, pathExists ? "method_not_allowed" : "not_found");
    if (req.method !== "GET" && req.method !== "HEAD") {
      csrfCheck(req);
      // The body is read whole first and the caller looked up again: a request held open does not keep an account or
      // rights that were taken away meanwhile.
      if (req.body) {
        req = new Request(req, { body: await readBody(req, MAX_APP_BODY) });
        user = await resolveUser(req, env);
      }
    }
    // An address does not belong in a path, where the request logs would keep it: the pages send "-" and name it in the body.
    if (r.parts.includes(":email") && p.email === "-") {
      const { email } = await readJson(req.clone() as Request);
      if (typeof email !== "string") throw new HttpError(400, "invalid_email");
      p.email = email;
    }
    let acc = null as unknown as AccountInfo;
    if (r.scope === "user") acc = requireAccount(user);
    else if (r.scope === "admin") requireAdminUser(user);
    const t = tallyOf(env);
    if (t && r.scope !== "admin") t.account = user.account?.id ?? "";
    return r.handler({ req, env, url, p, dev: null as unknown as DeviceCtx, user, acc });
  }
  if (!r) throw new HttpError(pathExists ? 405 : 404, pathExists ? "method_not_allowed" : "not_found");
  if (r.scope !== "public" && r.scope !== "device") throw new HttpError(404, "not_found");
  let dev = null as unknown as DeviceCtx;
  if (r.scope === "device") dev = await authDevice(req, env, ctx);
  // whose usage this is (meter.ts): the computer's account; administration and everything without one is shared
  const t = tallyOf(env);
  if (t && r.scope === "device" && !path.startsWith("/api/admin/")) t.account = dev.accountId;
  const res = await r.handler({ req, env, url, p, dev, ctx, user: null as unknown as UserCtx, acc: null as unknown as AccountInfo });
  // every device response says which version the administrator wants this computer to run (DESIGN section 49)
  return r.scope === "device" ? T.withTargetHeaders(env, res, undefined, T.deviceChannel(dev.updateChannel, req.headers.get("user-agent")), true, T.systemOf(req.headers.get("user-agent"))) : res;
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
  out.headers.set("content-security-policy", isApp ? APP_CSP : pathname === "/privacy" && out.status === 200 ? PAGE_CSP : PLAIN_CSP);
  if (isApi && !out.headers.has("cache-control")) out.headers.set("cache-control", "no-store");
  return out;
}

export default {
  async fetch(req: Request, env: Env, ctx?: ExecutionContext): Promise<Response> {
    const t = newTally();
    t.requests = 1;
    const counted = metered(env, t);
    const pn = new URL(req.url).pathname;
    const isApi = pn.startsWith("/api/") || pn.startsWith("/app/api/");
    try {
      return finish(await route(req, counted, ctx), isApi, pn);
    } catch (e) {
      if (e instanceof HttpError) {
        const headers: Record<string, string> = {};
        if (e.status === 401 && new URL(req.url).pathname.startsWith("/api/")) headers["www-authenticate"] = "Bearer";
        return finish(json({ error: e.code, ...e.extra }, e.status, headers), true, pn);
      }
      // never log request content or tokens, only the error class
      console.error("unhandled", e instanceof Error ? e.name + ": " + e.message.slice(0, 200) : typeof e);
      return finish(json({ error: "internal" }, 500), true, pn);
    } finally {
      record(env, t, ctx);
    }
  },

  // Two crons (wrangler.toml): the ten-minute one runs the jobs only. Everything else, the daily cron and a run without a
  // cron text (started by hand, or a test), does the nightly work.
  async scheduled(controller: ScheduledController, base: Env, ctx: ExecutionContext): Promise<void> {
    const t = newTally();
    t.requests = 1;
    const env = metered(base, t);
    const done = async () => {
      record(base, t);
      await flushUsage(base);
    };
    ctx.waitUntil(ensureSchema(env).then(async () => {
      if (controller.cron === JOBS_CRON) return runJobs(env);
      await step("reconcileQuotas", () => reconcileQuotas(env), undefined); // before pruning: the admin numbers start from the true counts
      await step("runCron", () => runCron(env), null);
      await step("diagCleanup", () => diagCleanup(env), undefined);
      await step("reconcileQuotas", () => reconcileQuotas(env), undefined); // after the GC pass: corrects accounts.used_bytes (0.8.0 storage quota)
      await step("backfillUsageDaily", () => backfillUsageDaily(env, Date.now()), 0); // once
      await step("recordUsageDaily", () => recordUsageDaily(env, Date.now()), undefined); // today's point of the usage graph (0.9.0)
      await step("usageNightly", () => usageNightly(env, Date.now()), undefined); // release files' size, old counts go
    }).finally(done));
  },
} satisfies ExportedHandler<Env>;
