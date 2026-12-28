// Deleting an account (DESIGN sections 95 and 117). Website only, no route that deletes for a computer: a stolen login
// must not be able to erase anybody, not even its own person.
import * as Del from "../accountDelete";
import type { Actor, UserCtx } from "../auth";
import * as T from "../target";
import { A, type Add } from "./types";

const actor = (u: UserCtx): Actor => ({ label: u.email, email: u.email });

export function register(add: Add): void {
  add("GET", "/app/api/account/deletion", "user", (c) => Del.selfDeletionInfo(c.env, actor(c.user), c.acc.id));
  add("POST", "/app/api/account/delete-code", "user", (c) => Del.sendDeletionCode(c.env, actor(c.user), c.acc.id));
  add("POST", "/app/api/account/delete", "user", async (c) => {
    const res = await Del.deleteOwnAccount(c.req, c.env, actor(c.user), c.acc.id);
    const { deletion_id } = (await res.clone().json()) as { deletion_id: string };
    c.ctx?.waitUntil(Del.startDeletion(c.env, deletion_id).catch((e) => console.error("own deletion", e instanceof Error ? e.name : typeof e)));
    return res;
  });
  add("GET", "/api/account/deletion", "device", (c) => Del.selfDeletionSetting(c.env));
  add("GET", `${A}/self-delete`, "admin", (c) => Del.selfDeletionSetting(c.env));
  add("PUT", `${A}/self-delete`, "admin", (c) => Del.setSelfDeletion(c.req, c.env, actor(c.user)));
  add("GET", "/api/admin/self-delete", "device", async (c) => {
    await T.requireAdminDevice(c.env, c.dev);
    return Del.selfDeletionSetting(c.env);
  });
  add("PUT", "/api/admin/self-delete", "device", async (c) => {
    const email = await T.requireAdminDevice(c.env, c.dev);
    return Del.setSelfDeletion(c.req, c.env, { label: "device:" + email, email });
  });
  add("GET", `${A}/accounts/:id/deletion-preview`, "admin", (c) => Del.deletionPreview(c.env, actor(c.user), c.p.id!));
  add("POST", `${A}/accounts/:id/delete`, "admin", (c) => Del.deleteAccount(c.req, c.env, actor(c.user), c.p.id!));
  add("GET", `${A}/deletions`, "admin", (c) => Del.listDeletions(c.env, c.url));
  add("GET", `${A}/deletions/:id`, "admin", (c) => Del.getDeletion(c.env, c.p.id!));
  add("POST", `${A}/deletions/:id/run`, "admin", (c) => Del.runDeletion(c.env, c.p.id!));
}
