import { A, enc, type Call } from "./http";

// ---- backup retention (admin, DESIGN section 34) ----
export const RULE_KEYS = ["keep_last", "keep_hourly", "keep_daily", "keep_weekly", "keep_monthly", "keep_yearly"] as const;
export type RuleKey = (typeof RULE_KEYS)[number];
export type Rules = Record<RuleKey, number>;
export type RuleOverride = Record<RuleKey, number | null>;
export interface RetentionPolicy {
  rules: Rules;
  limit_bytes: number;
}
export interface RetentionOverride {
  rules: RuleOverride;
  limit_bytes: number | null;
}
export interface RetentionConfig {
  default: RetentionPolicy;
  /** false while nothing is stored: the built-in defaults are shown */
  stored: boolean;
  builtin: RetentionPolicy;
  bounds: { max_rule: number; min_limit_bytes: number; max_limit_bytes: number };
  accounts: { id: string; name: string; used_bytes: number; override: RetentionOverride }[];
}
/** what the form sends to the preview and save routes; a missing field of an override means inherit */
export interface RetentionDraft {
  default: { [K in RuleKey]: number } & { limit_bytes: number };
  overrides: Record<string, Partial<Record<RuleKey, number | null>> & { limit_bytes?: number | null }>;
}
export interface RetentionPreviewAccount {
  account_id: string;
  name: string;
  used_bytes: number;
  projected_bytes: number;
  head_bytes: number;
  freed_bytes: number;
  limit_bytes: number;
  rules: Rules;
  snapshots_now: number;
  snapshots_after: number;
  removed_by_rules: number;
  removed_by_limit: number;
  growth_bytes_per_day: number;
  full_by: string | null;
}
export interface RetentionPreview {
  generated_at: number;
  accounts: RetentionPreviewAccount[];
  totals: { snapshots_removed: number; freed_bytes: number };
}
export interface CleanupResult {
  snapshots_removed: number;
  removed_by_rules: number;
  removed_by_limit: number;
  blobs_deleted: number;
  bytes_before: number;
  bytes_after: number;
}

export interface BackupApi {
  /** storage limit override in bytes; null = back to the default */
  setQuota(id: string, bytes: number | null): Promise<void>;
  retention(): Promise<RetentionConfig>;
  /** read-only: what the draft policy would do if applied now */
  previewRetention(draft: RetentionDraft): Promise<RetentionPreview>;
  saveRetention(draft: RetentionDraft): Promise<void>;
  /** prune (rules, then the storage limit) and collect blobs for one account now, using the stored policy */
  cleanup(id: string): Promise<CleanupResult>;
}

export function backupApi({ get, http }: Call): BackupApi {
  return {
    async setQuota(id, bytes) {
      await http("PUT", A + `accounts/${enc(id)}/quota`, { quota_bytes: bytes });
    },
    retention: () => get<RetentionConfig>(A + "retention"),
    previewRetention: (draft) => http<RetentionPreview>("POST", A + "retention/preview", draft),
    async saveRetention(draft) {
      await http("PUT", A + "retention", draft);
    },
    cleanup: (id) => http<CleanupResult>("POST", A + `accounts/${enc(id)}/cleanup`, {}),
  };
}
