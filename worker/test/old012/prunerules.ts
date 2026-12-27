// The guard for going back from a newer foxsync (0.13 and later). A newer Worker marks its database when it holds
// backup rules that this one does not know (backup groups, changes that still wait). Cleaning up by this Worker's own,
// simpler rules would then delete versions that are meant to be kept, so it cleans up nothing.
const KNOWN_RULES = 1;

export const NEWER_RULES_MESSAGE = "A newer foxsync set the backup rules; nothing is cleaned up until this server is updated";

/** True when `prune_rules` holds a number higher than this Worker knows, or anything it cannot read. */
export async function rulesTooNew(env: Env): Promise<boolean> {
  const r = await env.DB.prepare("SELECT value FROM server_settings WHERE key = 'prune_rules'").first<{ value: unknown }>();
  if (r === null) return false;
  const v = String(r.value);
  return !(/^\d{1,4}$/.test(v) && Number(v) <= KNOWN_RULES);
}
