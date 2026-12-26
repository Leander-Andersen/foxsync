// Backup settings: what is kept, and for how long.
import * as R from "../retentionAdmin";
import { A, type Add } from "./types";

export function register(add: Add): void {
  add("POST", `${A}/accounts/:id/cleanup`, "admin", (c) => R.cleanupAccount(c.env, c.user, c.p.id!));
  add("GET", `${A}/retention`, "admin", (c) => R.getRetention(c.env));
  add("PUT", `${A}/retention`, "admin", (c) => R.putRetention(c.req, c.env, c.user));
  add("POST", `${A}/retention/preview`, "admin", (c) => R.previewRetention(c.req, c.env));
}
