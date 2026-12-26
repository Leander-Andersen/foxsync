/** Error codes of limits and backup. errors.ts joins the areas. */
export const BACKUP: Record<string, string> = {
  invalid_quota_bytes: "Enter a size from 100 MiB to 1 PB, or clear the field to use the default.",
  quota_below_100_mib: "The limit cannot be smaller than 100 MiB: the next cleanup would remove all older versions of this account.",
};
