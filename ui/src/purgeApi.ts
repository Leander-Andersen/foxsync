// The website's calls for removing a deleted profile for good and for starting over with a new key (DESIGN section 93).
import { http } from "./backend";

export interface DeletedWithDate {
  id: string;
  name: string;
  deleted_at: number;
  remove_at: number;
}

export interface StartOverStatus {
  running: boolean;
  account_name: string;
  has_key: boolean;
  can_start: boolean;
  /** connected computers that have a key of the account */
  holders: { id: string; name: string }[];
  /** when a key is lost: every connected computer, each to be confirmed as not having it */
  confirm: { id: string; name: string; last_seen_at: number | null; has_other_key: boolean }[];
  /** connected computers that cannot say whether they have the lost key; nothing starts while there is one */
  unknown: { id: string; name: string; why: "never" | "old" | "more" }[];
  /** removed computers that had a lost key */
  removed: { id: string; name: string; revoked_at: number }[];
  /** synced profiles only the lost key protects, the deleted ones included */
  deletes: string[];
  keeps: string[];
}

export const purgeApi = {
  deletedProfiles: async () => (await http<{ profiles: DeletedWithDate[] }>("GET", "api/deleted-profiles")).profiles,
  /** done false: there is more to remove, call again */
  deleteNow: (pid: string) => http<{ done: boolean }>("DELETE", `api/profiles/${encodeURIComponent(pid)}`),
  startOverStatus: () => http<StartOverStatus>("GET", "api/start-over"),
  /**
   * With the account's name and the ticked computers it starts; without, it goes on with the one under way.
   * running true: call again.
   */
  startOver: (accountName?: string, withoutKey?: string[]) =>
    http<{ running: boolean }>("POST", "api/start-over", accountName === undefined ? {} : { account_name: accountName, without_key: withoutKey ?? [] }),
};
