import type { ComputerHealth } from "../types";
import type { PageResult } from "../listcore.ts";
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
  available: { version: string; plain: boolean; windows?: boolean; min_version: string | null; published_at: string | null }[];
  /** computers a change of the server channel reaches (absent on an older server) */
  devices_following?: number;
  devices_by_version: { version: string | null; os?: string | null; count: number }[];
  /** what Windows computers get (a release may have no Windows programs); absent on an older server */
  windows?: { version: string | null; channels: { main: string | null; beta: string | null }; commit_floor: { main: string | null; beta: string | null }; lock_without_windows: boolean };
  /** the minimum agent version for syncing changes (DESIGN section 58); absent on an older server */
  commit_floor?: { main: string | null; beta: string | null; main_default: string | null; main_chosen: string | null; main_options: string[] };
}

export interface AdminDevice {
  id: string;
  name: string;
  account: { id: string | null; name: string; emails: string[] };
  agent_version: string | null;
  last_seen_at: number | null;
  created_at: number;
  revoked_at: number | null;
  blocked: boolean;
  /** what it said about its own state (DeviceInfo.health) */
  health?: ComputerHealth | null;
  /** whether the computer has sent something it can be recognised by */
  hardware: "known" | "virtual" | "none";
  /** connected or not, it looks like a blocked computer */
  matches_block?: boolean;
  own_account?: boolean;
}

export type Blocking = "ok" | "no_settings_key" | "invalid_settings_key";

export interface AdminDeviceList extends PageResult<AdminDevice> {
  counts: { n: number; blocked: number; matches_block: number; without_hardware: number };
  versions: string[];
  blocking: Blocking;
  /** blocks that refuse nobody now, without the SETTINGS_KEY they were made with */
  stale_blocks: number;
  /** blocks of computers that are gone with their account */
  orphan_blocks: { id: string; at: number; by: string }[];
  /** refused computers nobody has let in */
  refused: number;
}

/** One time a blocked computer was turned away. */
export interface Refusal {
  id: string;
  at: number;
  code: string;
  name: string;
  account: { id: string | null; name: string; emails: string[] };
  /** the blocked computer; name null when it is gone with its account */
  block: { id: string; name: string | null };
  matched: string[];
  shared: number;
  of: number;
  /** only the mainboard and one network card matched */
  board_only: boolean;
  allowed_at: number | null;
}

/** A computer with hardware in common with another: `shared` of `of` parts; `match` = a block of one refuses the other. */
export interface SameDevice extends AdminDevice {
  shared: number;
  of: number;
  match: boolean;
  board_only: boolean;
}

export interface AdminDeviceDetail extends AdminDevice {
  /** no other computer of the account has shown that it holds its key (an older server: absent) */
  only_key?: boolean;
  parts: { nic: number; disk: number; board: number };
  blockable: "ok" | "no_hardware_id" | "too_few_parts" | Blocking;
  blocking: Blocking;
  same: SameDevice[];
  block: { at: number; by: string; reason: string | null; stale: boolean; let_in: number } | null;
  /** other blocked computers whose block refuses this one too */
  block_matches: { id: string; name: string; board_only: boolean }[];
  profiles: { name: string; family: string; local_name: string }[];
  audit: { at: number; actor: string; action: string }[];
}

export interface DeviceQuery {
  q: string;
  state: string;
  version: string;
  hardware: string;
  sort: string;
  /** only the computers of this account (the account page links here) */
  account: string;
}

export interface DevicesApi {
  devicesPage(o: DeviceQuery & { limit: number; cursor: string | null }): Promise<AdminDeviceList>;
  device(id: string): Promise<AdminDeviceDetail>;
  /** answers with the computers of `also` that had too little to be blocked and were only revoked */
  blockDevice(id: string, o: { reason: string; also: string[]; confirm_own: boolean }): Promise<{ revoked_only: { id: string; name: string }[] }>;
  refusals(o: { q: string; limit: number; cursor: string | null }): Promise<PageResult<Refusal>>;
  allowRefused(id: string): Promise<void>;
  /** answers with the computers whose blocks still refuse this one */
  unblockDevice(id: string, also: string[]): Promise<{ still_blocked_by: { id: string; name: string }[] }>;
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
    async devicesPage({ limit, cursor, ...filters }) {
      const u = new URLSearchParams({ limit: String(limit) });
      for (const [k, v] of Object.entries(filters)) if (v) u.set(k, v);
      if (cursor) u.set("cursor", cursor);
      const r = await get<Omit<AdminDeviceList, "rows"> & { devices: AdminDevice[] }>(A + "devices?" + u);
      return { ...r, rows: r.devices };
    },
    device: (id) => get<AdminDeviceDetail>(A + `devices/${enc(id)}`),
    blockDevice: (id, o) => http<{ revoked_only: { id: string; name: string }[] }>("POST", A + `devices/${enc(id)}/block`, o),
    async refusals({ q, limit, cursor }) {
      const u = new URLSearchParams({ limit: String(limit) });
      if (q) u.set("q", q);
      if (cursor) u.set("cursor", cursor);
      const r = await get<{ refusals: Refusal[]; next_cursor: string | null; total: number }>(A + "refusals?" + u);
      return { ...r, rows: r.refusals };
    },
    async allowRefused(id) {
      await http("POST", A + `refusals/${enc(id)}/allow`, {});
    },
    unblockDevice: (id, also) => http<{ still_blocked_by: { id: string; name: string }[] }>("POST", A + `devices/${enc(id)}/unblock`, { also }),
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
