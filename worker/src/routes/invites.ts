// Invitations and the login list. A computer of an administrator's account can list and invite (foxsync admin).
import * as L from "../accessList";
import type { Actor, UserCtx } from "../auth";
import * as C from "../listConnection";
import * as I from "../invites";
import { requireAdminDevice } from "../target";
import { A, type Add, type Ctx } from "./types";

const web = (u: UserCtx): Actor => ({ label: u.email, email: u.email });
const cli = async (c: Ctx): Promise<Actor> => {
  const email = await requireAdminDevice(c.env, c.dev);
  return { label: "device:" + email, email };
};

export function register(add: Add): void {
  add("GET", `${A}/invites`, "admin", (c) => I.listInvites(c.env, c.url));
  add("POST", `${A}/invites`, "admin", (c) => I.createInvites(c.req, c.env, web(c.user), c.url));
  add("POST", `${A}/invites/check`, "admin", (c) => I.checkInvites(c.req, c.env));
  add("POST", `${A}/invites/run`, "admin", (c) => I.runSlice(c.env));
  add("POST", `${A}/invites/retry`, "admin", (c) => I.retryHeld(c.env, web(c.user)));
  add("POST", `${A}/invites/resend-failed`, "admin", (c) => I.resendFailed(c.env, web(c.user), c.url));
  add("POST", `${A}/invites/:email/resend`, "admin", (c) => I.resendInvite(c.env, web(c.user), c.p.email!, c.url));
  add("DELETE", `${A}/invites/:email`, "admin", (c) => I.withdrawInvite(c.env, web(c.user), c.p.email!));
  // website only: a computer's token must not be able to say who gets to the sign-in page
  add("POST", `${A}/access-list/discover`, "admin", (c) => C.discover(c.req, c.env));
  add("POST", `${A}/access-list/connect`, "admin", (c) => C.connect(c.req, c.env, c.user));
  add("DELETE", `${A}/access-list/connection`, "admin", (c) => C.disconnect(c.env, c.user));
  add("DELETE", `${A}/access-list/former/:id`, "admin", (c) => C.forgetFormer(c.env, c.user, c.p.id!));
  add("GET", `${A}/access-list/check`, "admin", (c) => L.checkList(c.env));
  add("POST", `${A}/access-list/add`, "admin", (c) => L.addToList(c.req, c.env, c.user));
  add("POST", `${A}/access-list/remove`, "admin", (c) => L.removeFromList(c.req, c.env, c.user));
  add("GET", "/api/admin/invites", "device", async (c) => {
    await requireAdminDevice(c.env, c.dev);
    return I.listInvites(c.env, c.url);
  });
  add("POST", "/api/admin/invites", "device", async (c) => I.createInvites(c.req, c.env, await cli(c), c.url));
}
