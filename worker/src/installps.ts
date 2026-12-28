import { HttpError } from "./util";

const SAFE_ORIGIN = /^https?:\/\/[A-Za-z0-9.\-]+(:[0-9]{1,5})?$/;

/**
 * /install.ps1. foxsync for Windows is installed with the MSI from the Computers page (DESIGN section 120). The address
 * stays for one release so that an old instruction gets an answer: one sentence and an error, nothing is downloaded.
 */
export function installPowerShell(requestUrl: string): Response {
  const origin = new URL(requestUrl).origin;
  if (!SAFE_ORIGIN.test(origin)) throw new HttpError(400, "invalid_origin");
  // throw, not exit: run with "irm | iex", exit would close the window before the sentence can be read
  const body = `throw 'This script installs nothing any more: get the foxsync installer for Windows at ${origin}/app/#/devices'\n`;
  return new Response(body, { headers: { "content-type": "text/plain; charset=utf-8", "cache-control": "no-cache" } });
}
