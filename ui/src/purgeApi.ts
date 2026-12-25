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
  /** computers that have a key of the account */
  holders: { id: string; name: string }[];
  /** synced profiles only the lost key protects, the deleted ones included */
  deletes: string[];
  keeps: string[];
}

export const purgeApi = {
  deletedProfiles: async () => (await http<{ profiles: DeletedWithDate[] }>("GET", "api/deleted-profiles")).profiles,
  /** done false: there is more to remove, call again */
  deleteNow: (pid: string) => http<{ done: boolean }>("DELETE", `api/profiles/${encodeURIComponent(pid)}`),
  startOverStatus: () => http<StartOverStatus>("GET", "api/start-over"),
  /** with the account's name it starts; without, it goes on with the one under way. running true: call again */
  startOver: (accountName?: string) => http<{ running: boolean }>("POST", "api/start-over", accountName === undefined ? {} : { account_name: accountName }),
};
