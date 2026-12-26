import { A, enc, type Call } from "./http";

export interface AuditEntry {
  id: string;
  at: number;
  actor_email: string | null;
  action: string;
  target: string | null;
  detail: unknown;
}
export interface AuditPage {
  entries: AuditEntry[];
  next_before: string | null;
}

export interface AuditApi {
  audit(before?: string): Promise<AuditPage>;
}

export function auditApi({ get }: Call): AuditApi {
  return {
    audit: (before) => get<AuditPage>(A + "audit?limit=50" + (before ? "&before=" + enc(before) : "")),
  };
}
