// Mail settings. Website only: a computer's token must not be able to redirect mail, and a password on a command line
// ends up in the shell history.
import * as M from "../mail";
import { A, type Add } from "./types";

export function register(add: Add): void {
  add("GET", `${A}/settings-key`, "admin", (c) => M.settingsKey(c.env));
  add("GET", `${A}/mail`, "admin", (c) => M.getMail(c.env));
  add("PUT", `${A}/mail`, "admin", (c) => M.putMail(c.req, c.env, c.url, c.user));
  add("POST", `${A}/mail/test`, "admin", (c) => M.testMail(c.env, c.user));
  add("DELETE", `${A}/mail`, "admin", (c) => M.deleteMail(c.env, c.user));
}
