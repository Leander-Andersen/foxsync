import { A, enc, type Call } from "./http";
import type { Status } from "../csv";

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
}

export interface InvitesPage {
  invites: InviteRow[];
  next_cursor: string | null;
  total: number;
  mail_ready: boolean;
  mail_stopped: string | null;
  waiting: number;
  failed: number;
  list: {
    configured: boolean;
    used: number | null;
    max: number;
    missing: number | null;
    pending: number;
    removals: number;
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

export type InviteResult = "added" | "approved" | "exists" | "has_account" | "invalid";

export interface ListCheck {
  configured: boolean;
  missing: string[];
  extra: { email: string; asking: boolean }[];
  used: number | null;
  max: number;
}

export interface InvitesApi {
  invitesPage(p: { q: string; state: string; limit: number; cursor: string | null }): Promise<InvitesPage>;
  inviteStatus(emails: string[]): Promise<Record<string, Status>>;
  invite(people: { email: string; alias?: string | null; name: string }[], sendMail: boolean): Promise<{ results: { email: string; result: InviteResult }[] }>;
  inviteRun(): Promise<InviteRun>;
  inviteRetry(): Promise<unknown>;
  inviteResend(email: string): Promise<unknown>;
  inviteWithdraw(email: string): Promise<unknown>;
  listCheck(): Promise<ListCheck>;
  listAdd(emails: string[]): Promise<{ added: number }>;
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
    inviteStatus: (emails) => http("POST", A + "invites/check", { emails }),
    invite: (people, send_mail) => http("POST", A + "invites", { people, send_mail }),
    inviteRun: () => http("POST", A + "invites/run", {}),
    inviteRetry: () => http("POST", A + "invites/retry", {}),
    inviteResend: (email) => http("POST", A + `invites/${enc(email)}/resend`, {}),
    inviteWithdraw: (email) => http("DELETE", A + `invites/${enc(email)}`, {}),
    listCheck: () => get(A + "access-list/check"),
    listAdd: (emails) => http("POST", A + "access-list/add", { emails }),
    listRemove: (emails) => http("POST", A + "access-list/remove", { emails }),
  };
}
