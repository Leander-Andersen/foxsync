import { ENROLL_CODE_MINUTES } from "./enrollTtl.ts";

/** Error codes of computers and approval codes. errors.ts joins the areas. */
export const DEVICES: Record<string, string> = {
  device_not_found: "That device does not exist.",
  no_pending_enrollment: `No pending enrollment has that code. It may have expired (they last ${ENROLL_CODE_MINUTES} minutes), been approved already, or been typed wrongly.`,
  invalid_user_code: "That is not a valid code. Codes look like ABCD-2345.",
  too_many_wrong_codes: "Too many wrong codes in a short time. Wait ten minutes and try again.",
};
