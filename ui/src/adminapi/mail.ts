import type { Call } from "./http";

/** No calls yet. */
export interface MailApi {}

export function mailApi(_: Call): MailApi {
  return {};
}
