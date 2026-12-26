// Deleting an account (DESIGN section 95). Website only, no CLI route: a stolen login of an administrator's computer must
// not be able to erase people.
import * as Del from "../accountDelete";
import type { Actor, UserCtx } from "../auth";
import { A, type Add } from "./types";

const actor = (u: UserCtx): Actor => ({ label: u.email, email: u.email });

export function register(add: Add): void {
  add("GET", `${A}/accounts/:id/deletion-preview`, "admin", (c) => Del.deletionPreview(c.env, actor(c.user), c.p.id!));
  add("POST", `${A}/accounts/:id/delete`, "admin", (c) => Del.deleteAccount(c.req, c.env, actor(c.user), c.p.id!));
  add("GET", `${A}/deletions`, "admin", (c) => Del.listDeletions(c.env, c.url));
  add("GET", `${A}/deletions/:id`, "admin", (c) => Del.getDeletion(c.env, c.p.id!));
  add("POST", `${A}/deletions/:id/run`, "admin", (c) => Del.runDeletion(c.env, c.p.id!));
}
