// The audit log.
import { auditPage } from "../audit";
import { A, type Add } from "./types";

export function register(add: Add): void {
  add("GET", `${A}/audit`, "admin", (c) => auditPage(c.env, c.url));
}
