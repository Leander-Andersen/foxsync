import type { Confirm } from "./backup";
import type { PageResult } from "../listcore.ts";
import type { UpdateChannel } from "../types";
import { A, enc, type Call } from "./http";

export interface AdminAccountRow {
  id: string;
  name: string;
  primary_key_id: string | null;
  disabled_at: number | null;
  created_at: number;
  identities: string[];
  device_count: number;
  profile_count: number;
  bytes: number;
  /** administrator override of the storage limit; null = the default */
  quota_bytes?: number | null;
  /** administrator override of the update channel for this account (testing); null = follow the server */
  update_channel?: UpdateChannel | null;
  last_seen_at: number | null;
  /** the fields below came with 0.13 */
  used_bytes?: number;
  limit_bytes?: number;
  deleting_at?: number | null;
  backup_group?: { id: string; name: string } | null;
}
export interface AdminAccount {
  /** this is the signed-in administrator's own account (given with one account) */
  own_account?: boolean;
  deleting_at?: number | null;
  backup_group?: { id: string; name: string } | null;
  id: string;
  name: string;
  primary_key_id: string | null;
  disabled_at: number | null;
  created_at: number;
  quota_bytes?: number | null;
  update_channel?: UpdateChannel | null;
  used_bytes?: number;
  quota_default_bytes?: number;
  identities: { email: string; created_at: number; last_login_at: number | null }[];
  devices: { id: string; name: string; created_at: number; last_seen_at: number | null; revoked_at: number | null; agent_version?: string | null }[];
  profiles: { id: string; name: string; key_id: string | null; created_at: number; deleted_at: number | null; /** a deleted one: when it is removed for good */ remove_at?: number | null }[];
  keys: { key_id: string; created_at: number; /** how the check value was set: null = at creation; only 'votes' and 'accept' can be reset */ verifier_source?: "votes" | "accept" | null }[];
}
export type AccountState = "" | "active" | "disabled" | "deleting";
export type AccountSort = "name" | "seen" | "storage" | "created";
export type SignupStatus = "pending" | "approved" | "denied" | "all";

export interface SignupRequest {
  email: string;
  status: "pending" | "approved" | "denied";
  created_at: number;
  decided_at: number | null;
  decided_by: string | null;
}
export interface AdminEntry {
  email: string;
  added_by: string | null;
  added_at: number | null;
  bootstrap: boolean;
  removable: boolean;
}

export interface AccountsApi {
  accounts(): Promise<AdminAccountRow[]>;
  /** searched and paged (0.13 design 1.2); an older server ignores the search and answers with every account */
  accountsPage(o: { q: string; limit: number; cursor: string | null; state?: AccountState; sort?: AccountSort }): Promise<PageResult<AdminAccountRow>>;
  account(id: string): Promise<AdminAccount>;
  setDisabled(id: string, disabled: boolean): Promise<void>;
  rename(id: string, name: string): Promise<void>;
  /** login_list "adding": it goes on the Cloudflare login list by itself */
  attachEmail(id: string, email: string): Promise<{ login_list?: "adding" | "no_list" }>;
  /** login_list: what becomes of the address there (a server before 0.13 does not say). still_admin: administrator
   *  rights go by address, so detaching takes none away. */
  detachEmail(id: string, email: string): Promise<{ login_list?: "leaving" | "needed" | "by_hand" | "no_list"; still_admin?: boolean }>;
  /** `keepGroup`: the moved profiles keep the backup group of the account they came from */
  merge(target: string, source: string, keepGroup: boolean, confirm: Confirm): Promise<void>;
  /** per-account update channel for testing; null = follow the server */
  setAccountChannel(id: string, channel: UpdateChannel | null): Promise<void>;
  /** clear a key's check value and every pending proposal; its devices propose again (WS-13) */
  resetVerifier(id: string, keyId: string): Promise<void>;
  signupsPage(o: { status: SignupStatus; q: string; limit: number; cursor: string | null }): Promise<PageResult<SignupRequest>>;
  approveSignup(email: string, opts: { account_id?: string; name?: string }): Promise<void>;
  denySignup(email: string): Promise<void>;
  admins(): Promise<AdminEntry[]>;
  addAdmin(email: string): Promise<void>;
  removeAdmin(email: string): Promise<void>;
}

export function accountsApi({ get, http }: Call): AccountsApi {
  return {
    async accounts() {
      return (await get<{ accounts: AdminAccountRow[] }>(A + "accounts")).accounts;
    },
    async accountsPage({ q, limit, cursor, state, sort }) {
      const u = new URLSearchParams({ limit: String(limit) });
      if (q) u.set("q", q);
      if (state) u.set("state", state);
      if (sort) u.set("sort", sort);
      if (cursor) u.set("cursor", cursor);
      const r = await get<{ accounts: AdminAccountRow[]; next_cursor?: string | null; total?: number }>(A + "accounts?" + u);
      return { rows: r.accounts, next_cursor: r.next_cursor ?? null, total: r.total ?? r.accounts.length };
    },
    account: (id) => get<AdminAccount>(A + `accounts/${enc(id)}`),
    async rename(id, name) {
      await http("PATCH", A + `accounts/${enc(id)}`, { name });
    },
    async setDisabled(id, disabled) {
      await http("POST", A + `accounts/${enc(id)}/${disabled ? "disable" : "enable"}`);
    },
    async attachEmail(id, email) {
      return http<{ login_list?: "adding" | "no_list" }>("POST", A + `accounts/${enc(id)}/identities`, { email });
    },
    detachEmail: (id, email) => http<{ login_list?: "leaving" | "needed" | "by_hand" | "no_list"; still_admin?: boolean }>("DELETE", A + `accounts/${enc(id)}/identities/${enc(email)}`),
    async merge(target, source, keepGroup, confirm) {
      await http("POST", A + `accounts/${enc(target)}/merge`, { source, v: 2, keep_group: keepGroup, ...confirm });
    },
    async setAccountChannel(id, channel) {
      await http("PUT", A + `accounts/${enc(id)}/update-channel`, { channel });
    },
    async resetVerifier(id, keyId) {
      await http("POST", A + `accounts/${enc(id)}/keys/${enc(keyId)}/verifier/reset`, {});
    },
    async signupsPage({ status, q, limit, cursor }) {
      const u = new URLSearchParams({ status, limit: String(limit) });
      if (q) u.set("q", q);
      if (cursor) u.set("cursor", cursor);
      const r = await get<{ signups: SignupRequest[]; next_cursor?: string | null; total?: number }>(A + "signups?" + u);
      return { rows: r.signups, next_cursor: r.next_cursor ?? null, total: r.total ?? r.signups.length };
    },
    async approveSignup(email, opts) {
      await http("POST", A + `signups/${enc(email)}/approve`, opts);
    },
    async denySignup(email) {
      await http("POST", A + `signups/${enc(email)}/deny`);
    },
    async admins() {
      return (await get<{ admins: AdminEntry[] }>(A + "admins")).admins;
    },
    async addAdmin(email) {
      await http("POST", A + "admins", { email });
    },
    async removeAdmin(email) {
      await http("DELETE", A + `admins/${enc(email)}`);
    },
  };
}
