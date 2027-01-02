import m0001 from "../migrations/0001_init.sql";
import m0002 from "../migrations/0002_variants.sql";
import m0003 from "../migrations/0003_accounts.sql";
import m0004 from "../migrations/0004_diag.sql";
import m0005 from "../migrations/0005_sync_control.sql";
import m0006 from "../migrations/0006_key_verifier.sql";
import m0007 from "../migrations/0007_auto_update.sql";
import m0008 from "../migrations/0008_security_hardening.sql";
import m0009 from "../migrations/0009_key_endorsements.sql";
import m0011 from "../migrations/0011_snapshot_refs.sql";
import m0010 from "../migrations/0010_quotas.sql";
import m0012 from "../migrations/0012_retention.sql";
import m0013 from "../migrations/0013_drop_diag.sql";
import m0014 from "../migrations/0014_update_target.sql";
import m0016 from "../migrations/0016_key_verifier_votes.sql";
import m0017 from "../migrations/0017_gc_deleting_verifier_source.sql";
import m0018 from "../migrations/0018_chromium_family.sql";
import m0019 from "../migrations/0019_device_bases.sql";
import m0020 from "../migrations/0020_update_channel.sql";
import m0021 from "../migrations/0021_server_channel.sql";
import m0022 from "../migrations/0022_purge_and_new_key.sql";
import m0023 from "../migrations/0023_purge_fixes.sql";
import m0024 from "../migrations/0024_backup_groups.sql";
import m0025 from "../migrations/0025_device_hardware.sql";
import m0026 from "../migrations/0026_account_deletion.sql";
import m0027 from "../migrations/0027_mail_invites.sql";
import m0028 from "../migrations/0028_audit_index.sql";
import m0029 from "../migrations/0029_list_connection.sql";
import m0030 from "../migrations/0030_device_health.sql";
import m0031 from "../migrations/0031_device_system.sql";
import m0032 from "../migrations/0032_privacy.sql";
import m0033 from "../migrations/0033_limits.sql";
import m0034 from "../migrations/0034_prices.sql";
import m0035 from "../migrations/0035_reports.sql";
import { splitSql } from "./sqlsplit";

/**
 * Every file in worker/migrations/, bundled into the Worker as text (wrangler.toml [[rules]] for *.sql).
 * ADD NEW FILES HERE, in order; test/node/migrations.test.ts fails if a file is missing from this list.
 * `name` is the file name: it is what wrangler's own `d1 migrations apply` records in d1_migrations.
 *
 * Rules: forward-only and additive. Never edit an applied file. The previous Worker version must keep working on
 * the new schema (add tables/columns/indexes; split breaking changes over two releases).
 */
export interface Migration {
  name: string;
  sql: string;
}
export const MIGRATIONS: Migration[] = [
  { name: "0001_init.sql", sql: m0001 },
  { name: "0002_variants.sql", sql: m0002 },
  { name: "0003_accounts.sql", sql: m0003 },
  { name: "0004_diag.sql", sql: m0004 },
  { name: "0005_sync_control.sql", sql: m0005 },
  { name: "0006_key_verifier.sql", sql: m0006 },
  { name: "0007_auto_update.sql", sql: m0007 },
  { name: "0008_security_hardening.sql", sql: m0008 },
  { name: "0009_key_endorsements.sql", sql: m0009 },
  { name: "0010_quotas.sql", sql: m0010 },
  { name: "0011_snapshot_refs.sql", sql: m0011 },
  { name: "0012_retention.sql", sql: m0012 },
  { name: "0013_drop_diag.sql", sql: m0013 },
  { name: "0014_update_target.sql", sql: m0014 },
  { name: "0016_key_verifier_votes.sql", sql: m0016 },
  { name: "0017_gc_deleting_verifier_source.sql", sql: m0017 },
  { name: "0018_chromium_family.sql", sql: m0018 },
  { name: "0019_device_bases.sql", sql: m0019 },
  { name: "0020_update_channel.sql", sql: m0020 },
  { name: "0021_server_channel.sql", sql: m0021 },
  { name: "0022_purge_and_new_key.sql", sql: m0022 },
  { name: "0023_purge_fixes.sql", sql: m0023 },
  { name: "0024_backup_groups.sql", sql: m0024 },
  { name: "0025_device_hardware.sql", sql: m0025 },
  { name: "0026_account_deletion.sql", sql: m0026 },
  { name: "0027_mail_invites.sql", sql: m0027 },
  { name: "0028_audit_index.sql", sql: m0028 },
  { name: "0029_list_connection.sql", sql: m0029 },
  { name: "0030_device_health.sql", sql: m0030 },
  { name: "0031_device_system.sql", sql: m0031 },
  { name: "0032_privacy.sql", sql: m0032 },
  { name: "0033_limits.sql", sql: m0033 },
  { name: "0034_prices.sql", sql: m0034 },
  { name: "0035_reports.sql", sql: m0035 },
];

export function statementsOf(m: Migration): string[] {
  return splitSql(m.sql);
}
