import { ENROLL_CODE_MINUTES } from "./enrollTtl.ts";

/** Error codes of computers and approval codes. errors.ts joins the areas. */
export const DEVICES: Record<string, string> = {
  device_not_found: "That computer does not exist.",
  device_blocked: "An administrator has blocked this computer. It cannot be connected.",
  no_settings_key: "This server has no SETTINGS_KEY yet, so computers cannot be blocked. Whoever runs the server sets one with: npx wrangler secret put SETTINGS_KEY (32 random bytes in base64).",
  invalid_settings_key: "The server's SETTINGS_KEY is not 32 bytes in base64, so computers cannot be blocked.",
  no_hardware_id: "This computer has not sent a hardware id. You can remove it, not block it.",
  too_few_parts: "There is too little to recognise this computer again (a block needs two parts, not only disks). You can remove it.",
  own_computer: "This may be the computer you are using now. Tick the box to say that you know.",
  already_blocked: "This computer is already blocked. Reload the page.",
  not_same_hardware: "A ticked computer no longer has hardware in common with this one. Reload the page.",
  refusal_not_found: "That refusal is not there any more. Reload the page.",
  refusal_stale: "This was recorded under another SETTINGS_KEY. Ask the person to try to connect again.",
  not_blocked: "This computer is not blocked. Reload the page.",
  no_pending_enrollment: `No computer waiting for approval has that code. It may have expired (they last ${ENROLL_CODE_MINUTES} minutes), been approved already, or been typed wrongly.`,
  invalid_user_code: "That is not a valid code. Codes look like ABCD-2345.",
  too_many_wrong_codes: "Too many wrong codes in a short time. Wait ten minutes and try again.",
};
