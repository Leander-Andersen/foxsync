import { A, enc, type Call } from "./http";

/** Why the server will not delete an account. */
export type Refusal = "own_account" | "bootstrap_admin" | "last_admin" | "start_over_running";

export interface DeletionPreview {
  name: string;
  emails: number;
  addresses: string[];
  /** addresses it had earlier: what stands under them goes too */
  former_addresses?: string[];
  /** what has to be typed: one of the addresses, or the name of an account without one */
  confirm_with: "email" | "name";
  devices: number;
  profiles: number;
  versions: number;
  bytes: number;
  /** set when the account is being deleted already */
  deletion_id: string | null;
  refused: Refusal | null;
}

export type DeletionStep = "profiles" | "blobs" | "audit" | "rest" | "sweep";

export interface Deletion {
  id: string;
  state: "running" | "failed" | "done";
  step: DeletionStep;
  done: number;
  of: number;
  error_code: string | null;
  /** when the server tries a failed one again */
  retry_at?: number | null;
  /** backup files not yet gone from the storage */
  files_waiting?: number;
  /** an older server merged the account into another one meanwhile */
  merged_away?: boolean;
  requested_at: number;
  finished_at: number | null;
  /** the second round does not start before this */
  waits_until: number | null;
  /** null once the account is gone */
  name: string | null;
  counts: { emails?: number; devices?: number; profiles?: number; versions?: number; bytes?: number };
  /** addresses foxsync added to the login list and has not taken off yet; null once done */
  list_pending: number | null;
}

export interface DeletionApi {
  deletionPreview(accountId: string): Promise<DeletionPreview>;
  /** remove_by_hand: what foxsync had put on login lists that are not connected any more, said only here */
  deleteAccount(accountId: string, confirm: string): Promise<{ deletion_id: string; remove_by_hand?: { list_name: string | null; addresses: string[] }[] }>;
  deletions(): Promise<Deletion[]>;
  deletion(id: string): Promise<Deletion>;
  /** works for up to 20 seconds on the server */
  runDeletion(id: string): Promise<Deletion>;
}

export function deletionApi({ get, http }: Call): DeletionApi {
  return {
    deletionPreview: (id) => get<DeletionPreview>(A + `accounts/${enc(id)}/deletion-preview`),
    deleteAccount: (id, confirm) => http<{ deletion_id: string; remove_by_hand?: { list_name: string | null; addresses: string[] }[] }>("POST", A + `accounts/${enc(id)}/delete`, { confirm }),
    async deletions() {
      return (await get<{ deletions: Deletion[] }>(A + "deletions")).deletions;
    },
    deletion: (id) => get<Deletion>(A + `deletions/${enc(id)}`),
    runDeletion: (id) => http<Deletion>("POST", A + `deletions/${enc(id)}/run`, {}),
  };
}
