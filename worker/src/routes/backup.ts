// Backup settings: what is kept, and for how long. The website (/app/api/admin) and, for what the CLI does, an
// administrator's computer (/api/admin). Making and changing groups is on the website only (the preview is needed).
import * as G from "../backupGroups";
import * as R from "../retentionAdmin";
import * as T from "../target";
import { A, type Add, type Ctx } from "./types";

export function register(add: Add): void {
  add("POST", `${A}/accounts/:id/cleanup`, "admin", (c) => R.cleanupAccount(c.req, c.env, c.user.email, c.p.id!));
  add("GET", `${A}/retention`, "admin", (c) => R.getRetention(c.env));
  add("PUT", `${A}/retention`, "admin", (c) => R.putRetention(c.req, c.env, c.user.email));
  add("POST", `${A}/retention/preview`, "admin", (c) => R.previewRetention(c.req, c.env));

  add("POST", `${A}/backup/groups`, "admin", (c) => G.createGroup(c.req, c.env, c.user.email));
  add("PUT", `${A}/backup/groups/:id`, "admin", (c) => G.updateGroup(c.req, c.env, c.user.email, c.p.id!));
  add("DELETE", `${A}/backup/groups/:id`, "admin", (c) => G.deleteGroup(c.req, c.env, c.user.email, c.p.id!));

  const both = (method: string, path: string, h: (c: Ctx, actor: string) => Promise<Response>) => {
    add(method, `${A}/backup/${path}`, "admin", (c) => h(c, c.user.email));
    add(method, `/api/admin/backup/${path}`, "device", async (c) => h(c, "device:" + (await T.requireAdminDevice(c.env, c.dev))));
  };
  both("GET", "groups", (c) => G.listGroups(c.env, c.url));
  both("GET", "groups/:id", (c) => G.getGroup(c.env, c.p.id!));
  both("GET", "groups/:id/members", (c) => G.listMembers(c.env, c.url, c.p.id!));
  both("POST", "groups/:id/members", (c, actor) => G.changeMembers(c.req, c.env, actor, c.p.id!));
  both("POST", "preview", (c) => G.preview(c.req, c.env));
  both("GET", "accounts", (c) => G.searchAccounts(c.env, c.url));
  both("GET", "profiles", (c) => G.listProfiles(c.env, c.url));
  both("GET", "profiles/:id", (c) => G.getProfile(c.env, c.p.id!));
  both("GET", "changes", (c) => G.listChanges(c.env));
  both("POST", "changes/:id/cancel", (c, actor) => G.cancelChange(c.env, actor, c.p.id!));
}
