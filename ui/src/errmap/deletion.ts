/** Error codes of deleting an account. errors.ts joins the areas. */
export const DELETION: Record<string, string> = {
  confirm_mismatch: "What you typed is not one of this account's addresses.",
  invalid_confirm: "Type one of this account's addresses.",
  start_over_running: "This account is starting over with a new key. Wait until that is done, then try again.",
  storage_unavailable: "The file storage did not answer.",
  diag_unavailable: "The diagnostics database did not answer.",
  deletion_not_found: "There is no such deletion.",
  account_deleting: "This account is being deleted. Nothing can be added to it.",
};
