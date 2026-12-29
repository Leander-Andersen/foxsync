import { accountsApi, type AccountsApi } from "./accounts";
import { auditApi, type AuditApi } from "./audit";
import { backupApi, type BackupApi } from "./backup";
import { costsApi, type CostsApi } from "./costs";
import { deletionApi, type DeletionApi } from "./deletion";
import { devicesApi, type DevicesApi } from "./devices";
import type { Call } from "./http";
import { invitesApi, type InvitesApi } from "./invites";
import { mailApi, type MailApi } from "./mail";
import { reportsApi, type ReportsApi } from "./reports";

/** Every call of the admin section. Each area adds its calls in its own file. */
export interface AdminApi extends AccountsApi, BackupApi, AuditApi, DevicesApi, MailApi, InvitesApi, DeletionApi, CostsApi, ReportsApi {}

export function adminApi(call: Call): AdminApi {
  return { ...accountsApi(call), ...backupApi(call), ...auditApi(call), ...devicesApi(call), ...mailApi(call), ...invitesApi(call), ...deletionApi(call), ...costsApi(call), ...reportsApi(call) };
}
