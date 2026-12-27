// The audit log.
import { auditActions, auditPage } from "../audit";
import { requireAdminDevice } from "../target";
import { A, type Add } from "./types";

export function register(add: Add): void {
  add("GET", `${A}/audit`, "admin", (c) => auditPage(c.env, c.url));
  add("GET", `${A}/audit/actions`, "admin", async () => auditActions());
  add("GET", "/api/admin/audit", "device", async (c) => {
    await requireAdminDevice(c.env, c.dev);
    return auditPage(c.env, c.url);
  });
  add("GET", "/api/admin/audit/actions", "device", async (c) => {
    await requireAdminDevice(c.env, c.dev);
    return auditActions();
  });
}
