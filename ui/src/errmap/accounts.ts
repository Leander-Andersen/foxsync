/** Error codes of accounts, sign-ups and admins. errors.ts joins the areas. */
export const ACCOUNTS: Record<string, string> = {
  last_identity: "An account must keep at least one email. Attach another email first, then remove this one.",
  last_admin: "This is the last administrator and there is no server-configured admin, so it cannot be removed. Add another admin first.",
  bootstrap_admin: "This admin is set in the server configuration (BOOTSTRAP_ADMINS) and cannot be removed here.",
  identity_exists: "That email already belongs to an account.",
  identity_not_found: "That email is not attached to this account.",
  account_not_found: "That account does not exist (it may have been merged away). Reload the list.",
  admin_not_found: "That email is not an admin.",
  no_pending_signup: "There is no pending request from that email (it was already decided).",
  already_has_account: "This email already has an account.",
  too_many_signups: "There are too many open requests right now. Try again later.",
  same_account: "Choose a different account to merge from.",
  invalid_email: "That does not look like an email address.",
  invalid_account_id: "Choose an account.",
};
