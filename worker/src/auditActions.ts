// Every action the Worker writes into the audit log, with the name people read and the area it is grouped under.
// auditStmt (util.ts) takes only these, so a new action without a name does not compile; lines written with their own
// SQL are checked by test/workers/audit.test.ts. Old databases may hold actions that are not (or no longer) here: they
// are shown by their raw name.

export const AREAS = {
  accounts: "Accounts",
  computers: "Computers",
  backup: "Backup",
  updates: "Updates",
  keys: "Keys",
  server: "Server",
} as const;

type Def = { area: keyof typeof AREAS; label: string };

export const ACTIONS = {
  "account.delete": { area: "accounts", label: "Account deleted" },
  "account.disable": { area: "accounts", label: "Account disabled" },
  "account.enable": { area: "accounts", label: "Account enabled" },
  "account.merge": { area: "accounts", label: "Accounts merged" },
  "account.quota": { area: "accounts", label: "Storage limit changed" },
  "account.rename": { area: "accounts", label: "Account renamed" },
  "account.self_delete": { area: "accounts", label: "Deleting one's own account switched on or off" },
  "account.update_channel": { area: "accounts", label: "Account's update channel changed" },
  "access_list.add": { area: "accounts", label: "Added to the login list" },
  "access_list.remove": { area: "accounts", label: "Removed from the login list" },
  "access_list.connect": { area: "accounts", label: "Login list connected" },
  "access_list.change": { area: "accounts", label: "Login list changed" },
  "access_list.disconnect": { area: "accounts", label: "Login list disconnected" },
  "access_list.forget": { area: "accounts", label: "Old login list forgotten" },
  "invite.accept": { area: "accounts", label: "Invitation used" },
  "invite.create": { area: "accounts", label: "Invited" },
  "invite.resend": { area: "accounts", label: "Invitation sent again" },
  "invite.retry": { area: "accounts", label: "Invitation mail tried again" },
  "invite.withdraw": { area: "accounts", label: "Invitation withdrawn" },
  "report.delete": { area: "server", label: "Problem report deleted" },
  "report.done": { area: "server", label: "Problem report marked done or open again" },
  "report.mail": { area: "server", label: "Mail about problem reports switched on or off" },
  "costs.prices": { area: "server", label: "Prices for the Costs page changed" },
  "admin.add": { area: "accounts", label: "Administrator added" },
  "admin.remove": { area: "accounts", label: "Administrator removed" },
  "identity.attach": { area: "accounts", label: "Address added" },
  "identity.detach": { area: "accounts", label: "Address removed" },
  "signup.approve": { area: "accounts", label: "Sign-up approved" },
  "signup.deny": { area: "accounts", label: "Sign-up refused" },

  "account.sync_request": { area: "computers", label: "Sync asked for" },
  "account.sync_settings": { area: "computers", label: "Sync settings changed" },
  "device.allow": { area: "computers", label: "Blocked computer let in" },
  "device.block": { area: "computers", label: "Computer blocked" },
  "device.leave": { area: "computers", label: "Computer removed itself" },
  "device.matches_block": { area: "computers", label: "Connected computer looks like a blocked one" },
  "device.rename": { area: "computers", label: "Computer renamed" },
  "device.revoke": { area: "computers", label: "Computer removed" },
  "device.unblock": { area: "computers", label: "Computer unblocked" },
  "enrollment.approve": { area: "computers", label: "Computer connected" },
  "enrollment.bad_code": { area: "computers", label: "Wrong connection code typed" },
  "enrollment.blocked": { area: "computers", label: "Blocked computer turned away" },
  "enrollment.deny": { area: "computers", label: "Connection refused" },

  "profile.delete": { area: "backup", label: "Profile deleted" },
  "profile.purge": { area: "backup", label: "Profile removed for good" },
  "profile.rename": { area: "backup", label: "Profile renamed" },
  "profile.set_head": { area: "backup", label: "Older version restored" },
  "profile.undelete": { area: "backup", label: "Profile brought back" },
  "backup.cancel": { area: "backup", label: "Backup change cancelled" },
  "backup.group.create": { area: "backup", label: "Backup group made" },
  "backup.group.delete": { area: "backup", label: "Backup group deleted" },
  "backup.group.members": { area: "backup", label: "Members of a backup group changed" },
  "backup.group.update": { area: "backup", label: "Backup group changed" },
  "retention.cleanup": { area: "backup", label: "Cleanup run" },
  "retention.update": { area: "backup", label: "Backup settings changed" },

  "min_main_version.clear": { area: "updates", label: "Minimum version removed" },
  "min_main_version.set": { area: "updates", label: "Minimum version set" },
  "privacy.set": { area: "server", label: "Who is responsible for privacy changed" },
  "update_channel.set": { area: "updates", label: "Update channel changed" },
  "update_target.clear": { area: "updates", label: "Update version lock removed" },
  "update_target.rollback": { area: "updates", label: "Rolled back to a version" },
  "update_target.set": { area: "updates", label: "Update version set" },

  "account.start_over": { area: "keys", label: "Started over with a new key" },
  "key.self_denied": { area: "keys", label: "Computer's key refused" },
  "key.self_register": { area: "keys", label: "Computer registered its key" },
  "key.verifier_accept": { area: "keys", label: "Key check accepted" },
  "key.verifier_promoted": { area: "keys", label: "Key check confirmed by computers" },
  "key.verifier_reset": { area: "keys", label: "Key check reset" },

  "diag.ask": { area: "server", label: "Asked a person for detailed diagnostics" },
  "diag.unask": { area: "server", label: "Took back the question for detailed diagnostics" },
  "diag.off": { area: "server", label: "Diagnostics switched off" },
  "diag.on": { area: "server", label: "Diagnostics switched on" },
  "mail.delete": { area: "server", label: "Mail settings removed" },
  "mail.test": { area: "server", label: "Test mail sent" },
  "mail.update": { area: "server", label: "Mail settings changed" },
} as const satisfies Record<string, Def>;

export type AuditAction = keyof typeof ACTIONS;

/** The name and area of an action as it stands in the log, also of one this version does not know. */
export function describeAction(action: string): { label: string; area: string } {
  return Object.hasOwn(ACTIONS, action) ? ACTIONS[action as AuditAction] : { label: action, area: "other" };
}
