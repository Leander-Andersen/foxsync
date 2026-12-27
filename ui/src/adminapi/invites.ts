import { A, enc, type Call } from "./http";
import type { Outcome } from "../csv";

export type InviteState = "waiting" | "sent" | "no_mail" | "failed" | "used" | "withdrawn" | "expired";

export interface InviteRow {
  email: string;
  alias: string | null;
  name: string | null;
  state: InviteState;
  created_at: number;
  created_by: string;
  expires_at: number;
  sent_at: number | null;
  mail_error: string | null;
  list_pending: boolean;
  /** the address Cloudflare would not take on the login list */
  list_refused: string | null;
}

export interface InvitesPage {
  invites: InviteRow[];
  next_cursor: string | null;
  total: number;
  mail_ready: boolean;
  mail_stopped: string | null;
  /** absent on an older server */
  mail_test?: "ok" | "failed" | "never";
  mail_method?: "smtp" | "api";
  waiting: number;
  failed: number;
  /** open invitations by whether the mail got out; absent on an older server */
  mail_counts?: { sent: number; failed: number; unsent: number };
  /** how many of the failed ones "send all failed again" takes */
  failed_again: number;
  /** the mail server cannot be spoken to: nothing is tried before `until` */
  mail_held: { error: string; until: number } | null;
  list: {
    configured: boolean;
    used: number | null;
    max: number;
    missing: number | null;
    pending: number;
    removals: number;
    /** addresses Cloudflare would not take off */
    refused_removals: string[];
    last_error: string | null;
    checked_at: number | null;
  };
}

export interface InviteRun {
  waiting: number;
  sent: number;
  failed: number;
  next_at: number | null;
  stopped: string | null;
  list: { configured: boolean; pending: number; removals: number; error: string | null; next_at: number | null };
}

export type InviteResult = Outcome["result"];
export interface InvitePerson {
  email: string;
  alias?: string | null;
  name: string;
  /** invite although a request from the address was refused */
  invite_refused?: boolean;
}

export interface ListCheck {
  configured: boolean;
  missing: string[];
  extra: { email: string; asking: boolean }[];
  used: number | null;
  max: number;
}

export interface InvitesApi {
  invitesPage(p: { q: string; state: string; limit: number; cursor: string | null }): Promise<InvitesPage>;
  /** `dryRun`: only says what would happen (500 people a call, else 100) */
  invite(people: InvitePerson[], sendMail: boolean, dryRun?: boolean): Promise<{ results: Outcome[] }>;
  inviteResendFailed(): Promise<{ queued: number }>;
  inviteRun(): Promise<InviteRun>;
  inviteRetry(): Promise<unknown>;
  inviteResend(email: string): Promise<unknown>;
  inviteWithdraw(email: string): Promise<unknown>;
  listCheck(): Promise<ListCheck>;
  listAdd(emails: string[]): Promise<{ added: number; refused: string[] }>;
  listRemove(emails: string[]): Promise<{ removed: number }>;
}

export function invitesApi({ get, http }: Call): InvitesApi {
  return {
    invitesPage: (p) => {
      const q = new URLSearchParams({ limit: String(p.limit) });
      if (p.q) q.set("q", p.q);
      if (p.state) q.set("state", p.state);
      if (p.cursor) q.set("cursor", p.cursor);
      return get(A + "invites?" + q);
    },
    invite: (people, send_mail, dry_run) => http("POST", A + "invites", { people, send_mail, dry_run }),
    inviteResendFailed: () => http("POST", A + "invites/resend-failed", {}),
    inviteRun: () => http("POST", A + "invites/run", {}),
    inviteRetry: () => http("POST", A + "invites/retry", {}),
    inviteResend: (email) => http("POST", A + `invites/${enc(email)}/resend`, {}),
    inviteWithdraw: (email) => http("DELETE", A + `invites/${enc(email)}`, {}),
    listCheck: () => get(A + "access-list/check"),
    listAdd: (emails) => http("POST", A + "access-list/add", { emails }),
    listRemove: (emails) => http("POST", A + "access-list/remove", { emails }),
  };
}
