// Problem reports (design section 122).
import * as R from "../reports";
import * as T from "../target";
import { A, type Add } from "./types";

export function register(add: Add): void {
  add("POST", "/api/reports", "device", (c) => R.submit(c.req, c.env, c.dev, c.url.origin, c.ctx));
  add("GET", "/api/reports", "device", (c) => R.own(c.env, c.dev.accountId));
  add("GET", "/app/api/reports", "user", (c) => R.own(c.env, c.acc.id));
  add("GET", `${A}/reports`, "admin", (c) => R.list(c.env));
  add("GET", `${A}/reports/:number`, "admin", (c) => R.get(c.env, c.p.number!));
  add("POST", `${A}/reports/:number/done`, "admin", (c) => R.markDone(c.req, c.env, c.user, c.p.number!));
  add("DELETE", `${A}/reports/:number`, "admin", (c) => R.remove(c.env, c.user, c.p.number!));
  add("PUT", `${A}/report-mail`, "admin", (c) => R.setMail(c.req, c.env, c.user));
  add("GET", "/api/admin/reports", "device", async (c) => {
    await T.requireAdminDevice(c.env, c.dev);
    return R.list(c.env);
  });
  add("GET", "/api/admin/reports/:number", "device", async (c) => {
    await T.requireAdminDevice(c.env, c.dev);
    return R.get(c.env, c.p.number!);
  });
}
