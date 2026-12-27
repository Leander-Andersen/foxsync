// The diagnostics module (DESIGN section 101); 404 without the DIAG_DB binding.
import { adminSwitch, adminView, choose, need, receive, state } from "../diag/routes";
import { A, type Add } from "./types";

export function register(add: Add): void {
  add("GET", "/api/diag", "device", async (c) => state(c.env, await need(c.env), c.dev.accountId));
  add("PUT", "/api/diag/choice", "device", (c) => choose(c.env, c.req, c.dev.accountId));
  add("POST", "/api/diag/events", "device", (c) => receive(c.env, c.req, c.dev));
  add("GET", "/app/api/diag", "user", async (c) => state(c.env, await need(c.env), c.acc.id));
  add("PUT", "/app/api/diag/choice", "user", (c) => choose(c.env, c.req, c.acc.id));
  add("GET", `${A}/diag`, "admin", (c) => adminView(c.env, c.url));
  add("PUT", `${A}/diag`, "admin", (c) => adminSwitch(c.env, c.req, c.user));
}
