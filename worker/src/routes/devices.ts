// Computers: pending codes, revoking, and which version they run (also the CLI's routes for that).
import * as Dev from "../devicesAdmin";
import { adminListEnrollments } from "../enroll";
import * as H from "../hardware";
import * as T from "../target";
import { A, type Add, type Ctx } from "./types";

export function register(add: Add): void {
  // what the computers send about their hardware (DESIGN section 99)
  add("POST", "/api/enroll/hardware", "public", (c) => H.enrollHardware(c.req, c.env));
  add("POST", "/api/device/hardware", "device", (c) => H.deviceHardware(c.req, c.env, c.dev));
  // the CLI's routes, for administrators' computers
  const cli = async (c: Ctx) => {
    const email = await T.requireAdminDevice(c.env, c.dev);
    return { actor: { label: "device:" + email, email }, caller: { deviceId: c.dev.id } };
  };
  add("GET", "/api/admin/devices", "device", async (c) => Dev.listDevicesAdmin(c.env, c.url, (await cli(c)).caller));
  add("GET", "/api/admin/devices/:did", "device", async (c) => Dev.deviceDetail(c.env, c.p.did!, (await cli(c)).caller));
  add("POST", "/api/admin/devices/:did/block", "device", async (c) => {
    const { actor, caller } = await cli(c);
    return Dev.blockDevice(c.req, c.env, actor, c.p.did!, caller);
  });
  add("POST", "/api/admin/devices/:did/unblock", "device", async (c) => Dev.unblockDevice(c.req, c.env, (await cli(c)).actor, c.p.did!));
  add("GET", "/api/admin/refusals", "device", async (c) => {
    await cli(c);
    return Dev.listRefusals(c.env, c.url);
  });
  add("POST", "/api/admin/refusals/:rid/allow", "device", async (c) => Dev.allowRefused(c.env, (await cli(c)).actor, c.p.rid!));
  add("DELETE", "/api/admin/devices/:did", "device", async (c) => Dev.adminRevokeDevice(c.env, (await cli(c)).actor, c.p.did!));
  // the website's
  const web = (c: Ctx) => ({ actor: { label: c.user.email, email: c.user.email }, caller: { accountId: c.user.account?.id ?? null } });
  add("GET", `${A}/devices`, "admin", (c) => Dev.listDevicesAdmin(c.env, c.url, web(c).caller));
  add("GET", `${A}/devices/:did`, "admin", (c) => Dev.deviceDetail(c.env, c.p.did!, web(c).caller));
  add("POST", `${A}/devices/:did/block`, "admin", (c) => Dev.blockDevice(c.req, c.env, web(c).actor, c.p.did!, web(c).caller));
  add("POST", `${A}/devices/:did/unblock`, "admin", (c) => Dev.unblockDevice(c.req, c.env, web(c).actor, c.p.did!));
  add("GET", `${A}/refusals`, "admin", (c) => Dev.listRefusals(c.env, c.url));
  add("POST", `${A}/refusals/:rid/allow`, "admin", (c) => Dev.allowRefused(c.env, web(c).actor, c.p.rid!));
  add("GET", "/api/admin/update-target", "device", async (c) => {
    await T.requireAdminDevice(c.env, c.dev);
    return T.getTargetOverview(c.env);
  });
  add("PUT", "/api/admin/update-target", "device", async (c) => T.putTarget(c.req, c.env, "device:" + (await T.requireAdminDevice(c.env, c.dev))));
  add("DELETE", "/api/admin/update-target", "device", async (c) => T.clearTarget(c.env, "device:" + (await T.requireAdminDevice(c.env, c.dev))));
  add("PUT", "/api/admin/update-channel", "device", async (c) => T.putServerChannel(c.req, c.env, "device:" + (await T.requireAdminDevice(c.env, c.dev))));
  add("GET", `${A}/enrollments`, "admin", (c) => adminListEnrollments(c.env));
  add("DELETE", `${A}/devices/:did`, "admin", (c) => Dev.adminRevokeDevice(c.env, web(c).actor, c.p.did!));
  add("GET", `${A}/update-target`, "admin", (c) => T.getTargetOverview(c.env));
  add("PUT", `${A}/update-target`, "admin", (c) => T.putTarget(c.req, c.env, c.user.email));
  add("DELETE", `${A}/update-target`, "admin", (c) => T.clearTarget(c.env, c.user.email));
  add("PUT", `${A}/update-channel`, "admin", (c) => T.putServerChannel(c.req, c.env, c.user.email));
  add("PUT", `${A}/min-main-version`, "admin", (c) => T.putMinMain(c.req, c.env, c.user.email));
}
