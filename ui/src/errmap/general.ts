/** Error codes that belong to no single area. errors.ts joins the areas. */
export const GENERAL: Record<string, string> = {
  profile_not_found: "That profile does not exist (or was deleted).",
  unknown_snapshot: "That version no longer exists.",
  cross_site_blocked: "The request was blocked because it did not come from this page.",
  invalid_name: "Names must be 1 to 100 characters without control characters.",
  no_account: "This email address has no foxsync account yet. Ask for access first.",
  account_disabled: "This account was disabled by an administrator.",
  forbidden: "Only administrators can do that.",
  conflict_retry: "Something changed at the same moment. Nothing was done; try again.",
  sync_request_too_soon: "The computers were asked a moment ago. Give them a few seconds before asking again.",
  invalid_push_every_min: "Upload interval: choose a whole number of minutes from 1 to 240.",
  invalid_poll_every_min: "Check interval: choose a whole number of minutes from 1 to 60.",
  account_has_no_key: "The account has no encryption key yet. Connect the first computer first.",
};
