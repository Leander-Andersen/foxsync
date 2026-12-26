import { A, type Call } from "./http";

export interface AuditEntry {
  id: string;
  at: number;
  actor_email: string | null;
  action: string;
  target: string | null;
  detail: unknown;
  /** the action's name, and the names behind the ids (for what still exists) */
  label?: string;
  actor_name?: string | null;
  target_name?: string | null;
  target_account_id?: string | null;
  target_account_name?: string | null;
}
export interface AuditPage {
  entries: AuditEntry[];
  next_before: string | null;
  total?: number;
  /** counting stopped at `total` */
  total_more?: boolean;
}
export interface AuditActions {
  areas: { id: string; label: string }[];
  actions: { action: string; area: string; label: string }[];
}
export interface AuditFilter {
  q?: string;
  action?: string;
  person?: string;
  account?: string;
  from?: number;
  to?: number;
}

export interface AuditApi {
  auditPage(f: AuditFilter, limit: number, before: string | null): Promise<AuditPage>;
  auditActions(): Promise<AuditActions>;
}

export function auditApi({ get }: Call): AuditApi {
  return {
    auditPage(f, limit, before) {
      const u = new URLSearchParams({ limit: String(limit) });
      for (const [k, v] of Object.entries(f)) if (v !== undefined && v !== "") u.set(k, String(v));
      if (before) u.set("before", before);
      return get<AuditPage>(A + "audit?" + u);
    },
    auditActions: () => get<AuditActions>(A + "audit/actions"),
  };
}
