// What a computer says about its own state (agent/internal/health): listed codes and times only, never text, paths or
// names. The same lists are in agent/internal/health/health.go and ui/src/health.ts.
import type { DeviceCtx } from "./auth";
import { bad, json, readJson } from "./util";

export const HEALTH_CODES = [
  "program_missing", "program_mismatch", "signed_out", "update_required", "sync_stopped", "no_key", "server_unreachable",
  "sync_failing", "update_failed", "update_waiting", "autostart_off", "quota_full", "paused", "profile_conflict",
  "profile_unsent", "profile_browser_open",
];
export const HEALTH_WHY = [
  "other", "crashed", "offline", "timeout", "server_error", "refused", "login_refused", "account_disabled", "too_old",
  "quota", "disk_full", "no_permission", "blocked", "program_missing", "program_changed", "file_missing",
  "file_unreadable", "db_locked", "db_damaged", "browser_running", "changed_meanwhile", "key_missing", "bad_download",
  "conflict", "slow", "switched_off",
];

export interface HealthCode {
  code: string;
  since: number;
  why?: string;
}
export interface Health {
  at: number;
  codes: HealthCode[];
}

/** Device PUT /api/devices/me/health {codes}: replaces what is known. A code a newer agent has and this server does not is left out. */
export async function putHealth(req: Request, env: Env, dev: DeviceCtx): Promise<Response> {
  const list = (await readJson(req)).codes;
  if (!Array.isArray(list) || list.length > 40) bad("invalid_health");
  const out: HealthCode[] = [];
  for (const raw of list as unknown[]) {
    const c = raw as { code?: unknown; since?: unknown; why?: unknown } | null;
    if (typeof c !== "object" || c === null || typeof c.code !== "string" || typeof c.since !== "number" || !Number.isSafeInteger(c.since) || c.since < 0 || c.since > 4_102_444_800_000)
      bad("invalid_health");
    const { code, since, why } = c as { code: string; since: number; why?: unknown };
    if (!HEALTH_CODES.includes(code) || out.some((x) => x.code === code)) continue;
    out.push({ code, since, ...(typeof why === "string" && HEALTH_WHY.includes(why) ? { why } : {}) });
  }
  await env.DB.prepare("UPDATE devices SET health = ?1, health_at = ?2, health_version = ?3 WHERE id = ?4")
    .bind(JSON.stringify(out), Date.now(), dev.agentVersion ?? null, dev.id)
    .run();
  return json({ ok: true });
}

export const HEALTH_COLUMNS = "health, health_at, health_version";

/** The report of a device row, or null: it never sent one, or another version runs there now. */
export function healthOf(r: { health?: string | null; health_at?: number | null; health_version?: string | null; agent_version?: string | null }): Health | null {
  if (!r.health || (r.health_version ?? null) !== (r.agent_version ?? null)) return null;
  try {
    return { at: r.health_at ?? 0, codes: JSON.parse(r.health) as HealthCode[] };
  } catch {
    return null;
  }
}
