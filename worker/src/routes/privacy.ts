// Privacy (design section 113). The page itself (/privacy) is served in index.ts, to anybody.
import * as P from "../privacy";
import { A, type Add } from "./types";

export function register(add: Add): void {
  add("GET", "/app/api/privacy", "user", (c) => P.seenState(c.env, c.acc.id, c.url.origin));
  add("POST", "/app/api/privacy/seen", "user", (c) => P.markSeen(c.req, c.env, c.acc.id, c.url.origin));
  add("GET", "/app/api/export", "user", (c) => P.exportData(c.env, c.acc.id));
  add("GET", "/api/privacy", "device", (c) => P.seenState(c.env, c.dev.accountId, c.url.origin));
  add("POST", "/api/privacy/seen", "device", (c) => P.markSeen(c.req, c.env, c.dev.accountId, c.url.origin));
  add("GET", "/api/export", "device", (c) => P.exportData(c.env, c.dev.accountId));
  add("GET", `${A}/privacy`, "admin", (c) => P.getController(c.env));
  add("PUT", `${A}/privacy`, "admin", (c) => P.putController(c.req, c.env, { label: c.user.email, email: c.user.email }));
}
