// What the server costs (design section 121): the page in Admin and `foxsync admin costs`. Prices are changed on the
// website only.
import * as C from "../costs";
import * as T from "../target";
import { A, type Add } from "./types";

export function register(add: Add): void {
  add("GET", `${A}/costs`, "admin", (c) => C.overview(c.env));
  add("GET", "/api/admin/costs", "device", async (c) => (await T.requireAdminDevice(c.env, c.dev), C.overview(c.env)));
  add("GET", `${A}/costs/:id`, "admin", (c) => C.detail(c.env, c.p.id!));
  add("GET", "/api/admin/costs/:id", "device", async (c) => (await T.requireAdminDevice(c.env, c.dev), C.detail(c.env, c.p.id!)));
  add("PUT", `${A}/costs/prices`, "admin", (c) => C.putPrices(c.req, c.env, c.user.email));
}
