// The diagnostics module (DESIGN section 101); 404 without the DIAG_DB binding.
import { adminRequest, adminSwitch, adminView, choose, need, receive, receiveSteps, state } from "../diag/routes";
import * as T from "../target";
import { A, type Add } from "./types";

export function register(add: Add): void {
  add("GET", "/api/diag", "device", async (c) => state(c.env, await need(c.env), c.dev.accountId));
  add("PUT", "/api/diag/choice", "device", (c) => choose(c.env, c.req, c.dev.accountId));
  add("POST", "/api/diag/events", "device", (c) => receive(c.env, c.req, c.dev));
  add("GET", "/app/api/diag", "user", async (c) => state(c.env, await need(c.env), c.acc.id));
  add("PUT", "/app/api/diag/choice", "user", (c) => choose(c.env, c.req, c.acc.id));
  add("POST", "/api/diag/steps", "device", (c) => receiveSteps(c.env, c.req, c.dev));
  // the command line of an administrator's computer, read only
  add("GET", "/api/admin/diag", "device", async (c) => {
    await T.requireAdminDevice(c.env, c.dev);
    return adminView(c.env, c.url, c.dev.accountId);
  });
  add("GET", `${A}/diag`, "admin", (c) => adminView(c.env, c.url, c.user.account?.id ?? ""));
  add("PUT", `${A}/diag/request`, "admin", (c) => adminRequest(c.env, c.req, c.user, c.user.account?.id ?? ""));
  add("PUT", `${A}/diag`, "admin", (c) => adminSwitch(c.env, c.req, c.user));
}
