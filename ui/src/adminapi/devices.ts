import type { Enrollment, UpdateChannel } from "../types";
import { A, enc, type Call } from "./http";

/** Admin: which agent version the computers run (GET /app/api/admin/update-target). */
export interface UpdateTargetState {
  target: { version: string | null; rollback: boolean; source: "set" | "default"; stale: boolean };
  /** what the two channels resolve to now */
  channels: { main: string | null; beta: string | null };
  /** the channel every computer follows, unless an administrator set another for its account */
  server_channel: UpdateChannel;
  /** the lock (null = none) */
  stored: { version: string; rollback: boolean } | null;
  default_version: string | null;
  available: { version: string; plain: boolean; min_version: string | null; published_at: string | null }[];
  devices_by_version: { version: string | null; count: number }[];
  /** the minimum agent version for syncing changes (DESIGN section 58); absent on an older server */
  commit_floor?: { main: string | null; beta: string | null; main_default: string | null; main_chosen: string | null; main_options: string[] };
}

export interface DevicesApi {
  enrollments(): Promise<Enrollment[]>;
  revokeDevice(id: string): Promise<void>;
  /** the channel every computer follows */
  setServerChannel(channel: UpdateChannel): Promise<void>;
  /** the oldest published release the main channel may sync with (null: one release behind the newest) */
  setMinMainVersion(version: string | null): Promise<void>;
  updateTarget(): Promise<UpdateTargetState>;
  /** version null = back to the default (the newest plain release); rollback marks an explicit roll back */
  setUpdateTarget(version: string | null, rollback?: boolean): Promise<void>;
}

export function devicesApi({ get, http }: Call): DevicesApi {
  return {
    async enrollments() {
      return (await get<{ enrollments: Enrollment[] }>(A + "enrollments")).enrollments;
    },
    async revokeDevice(id) {
      await http("DELETE", A + `devices/${enc(id)}`);
    },
    async setServerChannel(channel) {
      await http("PUT", A + "update-channel", { channel });
    },
    async setMinMainVersion(version) {
      await http("PUT", A + "min-main-version", { version });
    },
    updateTarget: () => get<UpdateTargetState>(A + "update-target"),
    async setUpdateTarget(version, rollback) {
      if (version === null) await http("DELETE", A + "update-target");
      else await http("PUT", A + "update-target", { version, rollback: !!rollback });
    },
  };
}
