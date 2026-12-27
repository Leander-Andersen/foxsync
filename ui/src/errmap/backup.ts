/** Error codes of limits and backup. errors.ts joins the areas. */
export const BACKUP: Record<string, string> = {
  invalid_quota_bytes: "Enter a size from 100 MiB to 1 PB, or clear the field to use the default.",
  quota_below_100_mib: "The limit cannot be smaller than 100 MiB: the next cleanup would remove all older versions of this account.",
  invalid_limit_bytes: "Enter a storage limit from 0.1 to 10240 GiB, or leave the field empty.",
  would_delete: "This would delete old versions. Look at the numbers, then hold the button.",
  cannot_cancel: "A merge cannot be taken back.",
  is_cancellation: "A cancellation cannot be cancelled. Make the change again if you want it.",
  newer_rules: "A newer foxsync set the backup rules. Nothing is cleaned up until this server is updated.",
  changed_meanwhile: "Somebody changed this in the meantime. Reload the page and try again.",
  name_taken: "There is already a group with this name. Choose another name.",
  too_many_groups: "There are too many groups. Delete one you no longer use first.",
  too_late: "The day in which this change could be cancelled is over. Change the settings back by hand.",
  already_cancelled: "This change has already been cancelled. Reload the page.",
  change_not_found: "This change is no longer listed. Reload the page.",
  group_not_found: "This group no longer exists. Go back to the list of groups.",
  profile_not_found: "This synced profile no longer exists. Reload the page.",
  not_a_member: "This is no longer in the group. Reload the page.",
};
