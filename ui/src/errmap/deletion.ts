/** Error codes of deleting an account. errors.ts joins the areas. */
export const DELETION: Record<string, string> = {
  confirm_mismatch: "What you typed is not one of this account's addresses.",
  invalid_confirm: "Type one of this account's addresses.",
  start_over_running: "This account is starting over with a new key. Wait until that is done, then try again.",
  storage_unavailable: "The file storage did not answer.",
  diag_unavailable: "The diagnostics database did not answer.",
  deletion_not_found: "There is no such deletion.",
  self_delete_off: "This server does not let people delete their own account.",
  self_delete_no_mail: "This server cannot send mail just now, so your account cannot be deleted here. Ask an administrator.",
  self_delete_mail_failed: "The mail with the code could not be sent. Try again later, or ask an administrator.",
  self_delete_code_limit: "Three codes have been sent in the last hour. Use the newest one, or try again later.",
  code_required: "Type the code from the mail.",
  code_wrong: "That is not the code. Check the newest mail.",
  code_expired: "The code is not valid any more. Send a new one.",
  mail_not_set_up: "Set up mail first, under Admin, Mail.",
  account_deleting: "This account is being deleted. Nothing can be added to it.",
};
