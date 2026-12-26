/** Error codes of mail. errors.ts joins the areas. */
export const MAIL: Record<string, string> = {
  invalid_host: "Type the server's name, such as smtp.example.org. An address in numbers, a name inside your own network or this website's own name cannot be used.",
  invalid_port: "Choose port 465 or 587.",
  invalid_username: "Type the user name, at most 254 characters.",
  invalid_password: "The password can be at most 256 characters, on one line.",
  invalid_from_name: "The sender name can be at most 100 characters, on one line.",
  invalid_from_address: "The sender address must be one address, such as foxsync@example.org.",
  invalid_own_address: "Your own address cannot receive a test mail from here. Sign in with another administrator address.",
  non_ascii_address: "Addresses with letters outside a to z, such as æ, ø or å, cannot be used. Type another address.",
  invalid_limit: "Mails an hour must be a whole number from 1 to 2000.",
  password_required: "Type the password again. A saved password is only used with the server, port and user name it was typed for.",
  not_configured: "Save the mail settings first.",
  rate_limited: "Too many tries in a short time. Wait ten minutes and try again.",
  no_settings_key: "This server has no SETTINGS_KEY yet, so it cannot keep a password. The owner of the server has to add it; this page shows how.",
  invalid_settings_key: "The server's SETTINGS_KEY is not usable. The owner of the server has to set it again; this page shows how.",
  settings_key_changed: "The server's SETTINGS_KEY was changed. Type the mail password again and save.",
  invalid_box: "The saved password cannot be read. Type it again and save.",
};
