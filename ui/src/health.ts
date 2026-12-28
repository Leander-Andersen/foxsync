// How a computer stands, from what it told the server (agent/internal/health; DESIGN section 106). The codes are the
// same as in the agent and in worker/src/health.ts. A computer that is switched off is not a fault; one that is not
// heard from, or cannot tell, is never shown as fine. No imports of values, so that tests/unit.mjs can read it.
import type { DeviceInfo } from "./types";

export const RECENT_MS = 15 * 60_000;

const PRESS_REPAIR = "Press Repair in foxsync on that computer.";
const PRESS_RETRY = "Open foxsync on that computer and press Try again.";

/** Each code: broken or not, the reason, and what to do at that computer. */
export const CODES: Record<string, { broken?: true; text: string; fix: string }> = {
  program_missing: { broken: true, text: "A foxsync program file is missing. An antivirus program probably removed it.", fix: "If your security program warned about foxsync, tell your administrator before allowing it. Then press Repair in foxsync on that computer." },
  program_mismatch: { broken: true, text: "The two foxsync programs are not the same version.", fix: PRESS_REPAIR },
  signed_out: { broken: true, text: "It is signed out.", fix: "Connect it again in foxsync on that computer." },
  update_required: { broken: true, text: "It must update before it can sync changes.", fix: PRESS_RETRY },
  sync_stopped: { broken: true, text: "Background sync is not running.", fix: PRESS_REPAIR },
  no_key: { text: "It has no encryption key yet.", fix: "Share the key from a computer that has it." },
  server_unreachable: { text: "It could not reach the server.", fix: "Check the internet connection of that computer." },
  sync_failing: { text: "A sync did not finish.", fix: PRESS_RETRY },
  update_failed: { text: "The last update did not work.", fix: PRESS_RETRY },
  update_waiting: { text: "An update has waited for more than a day.", fix: PRESS_RETRY },
  autostart_off: { text: "foxsync does not start at sign-in there.", fix: PRESS_REPAIR },
  quota_full: { text: "A usage limit was reached.", fix: "Delete profiles you no longer need, or ask your administrator." },
  paused: { text: "Syncing is paused.", fix: "Resume it in foxsync on that computer, or under Settings." },
  profile_conflict: { text: "A profile has conflicts to choose.", fix: "Open Conflicts." },
  profile_unsent: { text: "Part of a profile has not been sent yet.", fix: "Close the browser on that computer." },
  profile_browser_open: { text: "A profile has waited more than a day for its browser to close.", fix: "Close the browser on that computer." },
};

// the person's own doing: still said wherever the computer is shown, not as a fault
const SWITCHED_OFF: { broken?: true; text: string; fix: string } = { text: "Background sync is turned off there, so it does not sync by itself.", fix: "Turn it on under Settings in foxsync on that computer." };

const WHY: Record<string, string> = {
  blocked: "An antivirus program blocked or removed a file.",
  offline: "The server could not be reached.",
  timeout: "The server could not be reached.",
  server_error: "The server had a fault.",
  disk_full: "The disk is full.",
  no_permission: "A file may not be written.",
  bad_download: "The download was damaged.",
  file_missing: "A file is missing.",
};

export interface ComputerProblem {
  code: string;
  broken: boolean;
  text: string;
  fix: string;
  since?: number;
}

export interface ComputerState {
  /** ok: heard from lately and all well. attention: it said what is wrong. away: not heard from lately. unknown: it cannot say (an old agent). server: an old server, which says nothing. */
  kind: "ok" | "attention" | "away" | "unknown" | "server";
  level: "ok" | "warn" | "bad" | "neutral";
  label: string;
  problems: ComputerProblem[];
  recent: boolean;
  /** last contact (null: never) */
  seen: number | null;
}

type Known = Pick<DeviceInfo, "health" | "last_seen_at"> & { too_old_to_sync?: boolean };

export function computerState(d: Known, now = Date.now()): ComputerState {
  const seen = d.last_seen_at ?? null;
  const recent = seen !== null && now - seen <= RECENT_MS;
  const codes = [...(d.health?.codes ?? [])];
  if (d.too_old_to_sync && !codes.some((c) => c.code === "update_required")) codes.unshift({ code: "update_required", since: 0 });
  const problems = codes
    .filter((c) => CODES[c.code])
    .map((c) => {
      const k = c.code === "sync_stopped" && c.why === "switched_off" ? SWITCHED_OFF : CODES[c.code]!;
      const why = c.why ? WHY[c.why] : undefined;
      return { code: c.code, broken: !!k.broken, text: why ? `${k.text} ${why}` : k.text, fix: k.fix, since: c.since || undefined };
    });
  const base = { problems, recent, seen };
  if (problems.length) return { ...base, kind: "attention", level: problems.some((p) => p.broken) ? "bad" : "warn", label: "Needs attention" };
  if (d.health === undefined) return { ...base, kind: "server", level: "neutral", label: "" };
  if (!recent) return { ...base, kind: "away", level: "neutral", label: seen === null ? "Not heard from yet" : "Not heard from since" };
  if (d.health === null) return { ...base, kind: "unknown", level: "neutral", label: "Does not report its state yet: update it" };
  return { ...base, kind: "ok", level: "ok", label: "Working" };
}
