// Computers: pending codes, revoking, and which version they run (also the CLI's routes for that).
import * as Dev from "../devicesAdmin";
import { adminListEnrollments } from "../enroll";
import * as T from "../target";
import { A, type Add } from "./types";

export function register(add: Add): void {
  add("GET", "/api/admin/update-target", "device", async (c) => {
    await T.requireAdminDevice(c.env, c.dev);
    return T.getTargetOverview(c.env);
  });
  add("PUT", "/api/admin/update-target", "device", async (c) => T.putTarget(c.req, c.env, "device:" + (await T.requireAdminDevice(c.env, c.dev))));
  add("DELETE", "/api/admin/update-target", "device", async (c) => T.clearTarget(c.env, "device:" + (await T.requireAdminDevice(c.env, c.dev))));
  add("PUT", "/api/admin/update-channel", "device", async (c) => T.putServerChannel(c.req, c.env, "device:" + (await T.requireAdminDevice(c.env, c.dev))));
  add("GET", `${A}/enrollments`, "admin", (c) => adminListEnrollments(c.env));
  add("DELETE", `${A}/devices/:did`, "admin", (c) => Dev.adminRevokeDevice(c.env, c.user, c.p.did!));
  add("GET", `${A}/update-target`, "admin", (c) => T.getTargetOverview(c.env));
  add("PUT", `${A}/update-target`, "admin", (c) => T.putTarget(c.req, c.env, c.user.email));
  add("DELETE", `${A}/update-target`, "admin", (c) => T.clearTarget(c.env, c.user.email));
  add("PUT", `${A}/update-channel`, "admin", (c) => T.putServerChannel(c.req, c.env, c.user.email));
  add("PUT", `${A}/min-main-version`, "admin", (c) => T.putMinMain(c.req, c.env, c.user.email));
}
