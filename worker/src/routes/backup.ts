// Backup settings: what is kept, and for how long. The website (/app/api/admin) and, for what the CLI does, an
// administrator's computer (/api/admin). Making and changing groups is on the website only (the preview is needed).
import * as G from "../backupGroups";
import * as R from "../retentionAdmin";
import * as T from "../target";
import { A, type Add, type Ctx } from "./types";

export function register(add: Add): void {
  add("POST", `${A}/accounts/:id/cleanup`, "admin", (c) => R.cleanupAccount(c.env, c.user.email, c.p.id!));
  add("GET", `${A}/retention`, "admin", (c) => R.getRetention(c.env));
  add("PUT", `${A}/retention`, "admin", (c) => R.putRetention(c.req, c.env, c.user.email));
  add("POST", `${A}/retention/preview`, "admin", (c) => R.previewRetention(c.req, c.env));

  add("POST", `${A}/backup/groups`, "admin", (c) => G.createGroup(c.req, c.env, c.user.email));
  add("PUT", `${A}/backup/groups/:id`, "admin", (c) => G.updateGroup(c.req, c.env, c.user.email, c.p.id!));
  add("DELETE", `${A}/backup/groups/:id`, "admin", (c) => G.deleteGroup(c.req, c.env, c.user.email, c.p.id!));

  // written out one by one: admin-writes.test.ts reads the routes from the source
  const web = (h: (c: Ctx, actor: string) => Promise<Response>) => (c: Ctx) => h(c, c.user.email);
  const computer = (h: (c: Ctx, actor: string) => Promise<Response>) => async (c: Ctx) => h(c, "device:" + (await T.requireAdminDevice(c.env, c.dev)));
  const listGroups: (c: Ctx, actor: string) => Promise<Response> = (c) => G.listGroups(c.env, c.url);
  add("GET", `${A}/backup/groups`, "admin", web(listGroups));
  add("GET", "/api/admin/backup/groups", "device", computer(listGroups));
  const getGroup: (c: Ctx, actor: string) => Promise<Response> = (c) => G.getGroup(c.env, c.p.id!);
  add("GET", `${A}/backup/groups/:id`, "admin", web(getGroup));
  add("GET", "/api/admin/backup/groups/:id", "device", computer(getGroup));
  const members: (c: Ctx, actor: string) => Promise<Response> = (c) => G.listMembers(c.env, c.url, c.p.id!);
  add("GET", `${A}/backup/groups/:id/members`, "admin", web(members));
  add("GET", "/api/admin/backup/groups/:id/members", "device", computer(members));
  const setMembers: (c: Ctx, actor: string) => Promise<Response> = (c, actor) => G.changeMembers(c.req, c.env, actor, c.p.id!);
  add("POST", `${A}/backup/groups/:id/members`, "admin", web(setMembers));
  add("POST", "/api/admin/backup/groups/:id/members", "device", computer(setMembers));
  const preview: (c: Ctx, actor: string) => Promise<Response> = (c) => G.preview(c.req, c.env);
  add("POST", `${A}/backup/preview`, "admin", web(preview));
  add("POST", "/api/admin/backup/preview", "device", computer(preview));
  const accounts: (c: Ctx, actor: string) => Promise<Response> = (c) => G.searchAccounts(c.env, c.url);
  add("GET", `${A}/backup/accounts`, "admin", web(accounts));
  add("GET", "/api/admin/backup/accounts", "device", computer(accounts));
  const profiles: (c: Ctx, actor: string) => Promise<Response> = (c) => G.listProfiles(c.env, c.url);
  add("GET", `${A}/backup/profiles`, "admin", web(profiles));
  add("GET", "/api/admin/backup/profiles", "device", computer(profiles));
  const profile: (c: Ctx, actor: string) => Promise<Response> = (c) => G.getProfile(c.env, c.p.id!);
  add("GET", `${A}/backup/profiles/:id`, "admin", web(profile));
  add("GET", "/api/admin/backup/profiles/:id", "device", computer(profile));
  const changes: (c: Ctx, actor: string) => Promise<Response> = (c) => G.listChanges(c.env);
  add("GET", `${A}/backup/changes`, "admin", web(changes));
  add("GET", "/api/admin/backup/changes", "device", computer(changes));
  const cancel: (c: Ctx, actor: string) => Promise<Response> = (c, actor) => G.cancelChange(c.req, c.env, actor, c.p.id!);
  add("POST", `${A}/backup/changes/:id/cancel`, "admin", web(cancel));
  add("POST", "/api/admin/backup/changes/:id/cancel", "device", computer(cancel));
}
