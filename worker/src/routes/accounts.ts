// Accounts, sign-up requests and administrators.
import * as Acc from "../accountsAdmin";
import * as Admins from "../admins";
import * as K from "../keys";
import * as Sign from "../signups";
import { requireAdminDevice } from "../target";
import { A, type Add } from "./types";

export function register(add: Add): void {
  add("GET", `${A}/accounts`, "admin", (c) => Acc.listAccounts(c.env, c.url));
  // the same lists for an administrator's computer (foxsync admin)
  add("GET", "/api/admin/accounts", "device", async (c) => {
    await requireAdminDevice(c.env, c.dev);
    return Acc.listAccounts(c.env, c.url);
  });
  add("GET", "/api/admin/signups", "device", async (c) => {
    await requireAdminDevice(c.env, c.dev);
    return Sign.listSignups(c.env, c.url);
  });
  add("GET", `${A}/accounts/:id`, "admin", (c) => Acc.getAccount(c.env, c.p.id!, c.user.account?.id ?? null));
  add("PATCH", `${A}/accounts/:id`, "admin", (c) => Acc.renameByAdmin(c.req, c.env, c.user, c.p.id!));
  add("POST", `${A}/accounts/:id/disable`, "admin", (c) => Acc.setDisabled(c.env, c.user, c.p.id!, true));
  add("POST", `${A}/accounts/:id/enable`, "admin", (c) => Acc.setDisabled(c.env, c.user, c.p.id!, false));
  add("POST", `${A}/accounts/:id/identities`, "admin", (c) => Acc.attachIdentity(c.req, c.env, c.user, c.p.id!, c.ctx));
  add("DELETE", `${A}/accounts/:id/identities/:email`, "admin", (c) => Acc.detachIdentity(c.env, c.user, c.p.id!, c.p.email!));
  add("PUT", `${A}/accounts/:id/quota`, "admin", (c) => Acc.setQuota(c.req, c.env, c.user, c.p.id!));
  add("POST", `${A}/accounts/:id/keys/:kid/verifier/reset`, "admin", (c) => K.resetKeyVerifier(c.req, c.env, c.user, c.p.id!, c.p.kid!));
  add("POST", `${A}/accounts/:id/merge`, "admin", (c) => Acc.mergeAccounts(c.req, c.env, c.user, c.p.id!));
  add("GET", `${A}/signups`, "admin", (c) => Sign.listSignups(c.env, c.url));
  add("POST", `${A}/signups/:email/approve`, "admin", (c) => Sign.approveSignup(c.req, c.env, c.user, c.p.email!));
  add("POST", `${A}/signups/:email/deny`, "admin", (c) => Sign.denySignup(c.env, c.user, c.p.email!));
  add("GET", `${A}/admins`, "admin", (c) => Admins.listAdmins(c.env));
  add("POST", `${A}/admins`, "admin", (c) => Admins.addAdmin(c.req, c.env, c.user));
  add("DELETE", `${A}/admins/:email`, "admin", (c) => Admins.removeAdmin(c.env, c.user, c.p.email!));
  add("PUT", `${A}/accounts/:id/update-channel`, "admin", (c) => Acc.setAccountChannel(c.req, c.env, c.user, c.p.id!));
}
