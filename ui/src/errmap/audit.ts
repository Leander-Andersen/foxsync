/** Error codes of the audit log. errors.ts joins the areas. */
export const AUDIT: Record<string, string> = {
  invalid_time: "That date could not be read. Choose it again.",
  invalid_action: "That action filter could not be read. Press Clear filters.",
  invalid_person: "The person filter is too long. Use fewer than 100 characters.",
  invalid_account: "That account filter could not be read. Press Clear filters.",
  invalid_before: "The log could not go on from there. Reload the page.",
};
