import type {
  AdminAccount,
  AdminAccountRow,
  AdminEntry,
  CleanupResult,
  RetentionConfig,
  RetentionDraft,
  RetentionPreview,
  AuditPage,
  AwaitingDevice,
  EnrollPreview,
  Conflict,
  ConflictGroup,
  ConflictRule,
  HistoryPage,
  JobState,
  KeyReport,
  RecoveryKeyInfo,
  LayerContent,
  LocalMapping,
  LocalProfile,
  LocalStatus,
  SetupItem,
  PendingVerifier,
  QueueItemDto,
  SetupItemResult,
  SetupState,
  Enrollment,
  Overview,
  DeleteProfileResult,
  Family,
  PurgeTrashResult,
  RestoreTrashResult,
  TrashEntry,
  NewProfileResult,
  Session,
  DeviceAutoUpdate,
  SyncSettings,
  SignupRequest,
  UiConfig,
  UpdateInfo,
  UpdateTargetState,
  UpdateChannel,
} from "./types";
import { friendlyError } from "./errors";

/** An error with a message a person can act on. */
export class ApiError extends Error {
  constructor(
    public code: string,
    message: string,
    public status = 0,
    public extra?: Record<string, unknown>,
    /** a partial result a failed job still produced (e.g. the per-profile outcomes of a sync) */
    public result?: any,
  ) {
    super(message);
  }
}

const TOKEN_KEY = "foxsync.ui.token";

/**
 * The page is opened with a one-time launch code (#c=..., valid about a minute, single use), never with
 * the session token itself, so the token is not in the browser's command line or history. Strip the
 * fragment at once, then trade the code for the token (POST /local-api/exchange) and keep that in
 * sessionStorage. A reload or a second tab has no code: it uses the stored token, or the page says the
 * link was used up.
 */
export async function adoptToken(): Promise<void> {
  const m = /[#&]c=([0-9a-f]{32})/.exec(location.hash);
  if (!m) return;
  const code = m[1]!;
  // `&go=/devices` opens that page (the tray's "Share key with ..." entry)
  const go = /[#&]go=(\/[A-Za-z0-9/_-]*)/.exec(location.hash);
  history.replaceState(null, "", location.pathname + location.search + "#" + (go ? go[1] : "/"));
  let tok = "";
  try {
    const res = await fetch("/local-api/exchange", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ code }),
      cache: "no-store",
      credentials: "same-origin",
    });
    if (res.ok) tok = ((await res.json()) as { token?: string }).token ?? "";
  } catch {
    /* the server is gone: the first request reports it */
  }
  if (!/^[0-9a-f]{64}$/.test(tok)) return; // used up or expired; an already stored token (reload) keeps working
  try {
    sessionStorage.setItem(TOKEN_KEY, tok);
  } catch {
    /* storage blocked: the token stays in memory only */
    memoryToken = tok;
  }
}
let memoryToken = "";

/**
 * A tiny authenticated request that counts as activity for the local server's idle timeout. A hidden tab does not
 * poll (PF-12), so without this the server would exit after 60 minutes underneath a tab that is still open. Returns
 * false when the server did not answer (the caller's own watcher reports that).
 */
export async function keepAlive(): Promise<boolean> {
  const tok = token();
  if (!tok) return false;
  try {
    const r = await fetch("/local-api/ping", { headers: { authorization: "Bearer " + tok }, cache: "no-store", credentials: "same-origin" });
    return r.ok;
  } catch {
    return false;
  }
}
function token(): string {
  try {
    return sessionStorage.getItem(TOKEN_KEY) ?? memoryToken;
  } catch {
    return memoryToken;
  }
}

export async function http<T>(method: string, url: string, body?: unknown, auth = false): Promise<T> {
  const headers: Record<string, string> = {};
  // the Worker wants a JSON content type on every mutation, also bodyless POST/DELETE
  if (body !== undefined || method !== "GET") headers["content-type"] = "application/json";
  if (auth) headers.authorization = "Bearer " + token();
  let res: Response;
  try {
    res = await fetch(url, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), cache: "no-store", credentials: "same-origin" });
  } catch {
    // a page left open: the local program may have ended, or the sign-in in front of the website may have run out
    throw new ApiError(
      "offline",
      auth
        ? "Cannot reach foxsync on this computer. Open it again from the application menu (Start menu on Windows) or the tray icon, and use the new window."
        : "Cannot reach the server. Check your connection, then reload the page (that also signs you in again).",
    );
  }
  const text = await res.text();
  let data: any = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    /* not JSON (e.g. an Access login page) */
  }
  if (!res.ok) {
    if (data?.error?.message) throw new ApiError(data.error.code ?? "error", data.error.message, res.status);
    const code = typeof data?.error === "string" ? data.error : "error";
    throw new ApiError(code, friendlyError(res.status, code, data ?? undefined), res.status, data ?? undefined);
  }
  if (data === null && text) throw new ApiError("bad_response", "The server answered with something that is not JSON. If you are behind Cloudflare Access, reload the page to sign in again.", res.status);
  return data as T;
}

export interface Backend {
  mode: "remote" | "local";
  /** canAdmin: approve, deny, revoke, delete and set heads (remote only). canRead: decrypt content (local only). */
  canAdmin: boolean;
  canRead: boolean;
  overview(): Promise<Overview>;
  history(pid: string, layer: string, before?: string): Promise<HistoryPage>;
  rename(pid: string, name: string): Promise<void>;
  /** account-wide sync settings (push / check intervals, pause), the same values in both modes */
  settings(): Promise<SyncSettings>;
  setSettings(patch: Record<string, unknown>): Promise<SyncSettings>;
}

export interface UninstallResult {
  done: string[];
  notes: string[];
}

export interface AdminApi {
  accounts(): Promise<AdminAccountRow[]>;
  account(id: string): Promise<AdminAccount>;
  setDisabled(id: string, disabled: boolean): Promise<void>;
  attachEmail(id: string, email: string): Promise<void>;
  detachEmail(id: string, email: string): Promise<void>;
  merge(target: string, source: string): Promise<void>;
  /** storage limit override in bytes; null = back to the default */
  setQuota(id: string, bytes: number | null): Promise<void>;
  /** per-account update channel for testing; null = follow the server */
  setAccountChannel(id: string, channel: UpdateChannel | null): Promise<void>;
  /** the channel every computer follows */
  setServerChannel(channel: UpdateChannel): Promise<void>;
  /** the oldest published release the main channel may sync with (null: one release behind the newest) */
  setMinMainVersion(version: string | null): Promise<void>;
  /** clear a key's check value and every pending proposal; its devices propose again (WS-13) */
  resetVerifier(id: string, keyId: string): Promise<void>;
  signups(status: "pending" | "approved" | "denied" | "all"): Promise<SignupRequest[]>;
  approveSignup(email: string, opts: { account_id?: string; name?: string }): Promise<void>;
  denySignup(email: string): Promise<void>;
  admins(): Promise<AdminEntry[]>;
  addAdmin(email: string): Promise<void>;
  removeAdmin(email: string): Promise<void>;
  enrollments(): Promise<Enrollment[]>;
  revokeDevice(id: string): Promise<void>;
  audit(before?: string): Promise<AuditPage>;
  retention(): Promise<RetentionConfig>;
  /** read-only: what the draft policy would do if applied now */
  previewRetention(draft: RetentionDraft): Promise<RetentionPreview>;
  saveRetention(draft: RetentionDraft): Promise<void>;
  updateTarget(): Promise<UpdateTargetState>;
  /** version null = back to the default (the newest plain release); rollback marks an explicit roll back */
  setUpdateTarget(version: string | null, rollback?: boolean): Promise<void>;
  /** prune (rules, then the storage limit) and collect blobs for one account now, using the stored policy */
  cleanup(id: string): Promise<CleanupResult>;
}

export interface RemoteBackend extends Backend {
  mode: "remote";
  admin: AdminApi;
  session(): Promise<Session>;
  signup(): Promise<void>;
  renameAccount(name: string): Promise<void>;
  /** keys from before 0.5.1 whose check value a device proposed but no second device agreed to yet (WS-13) */
  pendingVerifiers(): Promise<PendingVerifier[]>;
  acceptVerifier(keyId: string, deviceId: string, hashPrefix: string): Promise<void>;
  /** what is behind a pending code (name, time, country, key fingerprint); never consumes it */
  previewEnrollment(code: string): Promise<EnrollPreview>;
  approve(code: string): Promise<void>;
  deny(code: string): Promise<void>;
  revoke(id: string): Promise<void>;
  deleteProfile(pid: string): Promise<void>;
  /** undo a delete (the server keeps a deleted profile; only the signed-in user can do this) */
  undeleteProfile(pid: string): Promise<void>;
  /** "Ask my computers to sync": every daemon of the account syncs on its next poll. Returns the server time of the request. */
  requestSync(): Promise<number>;
}

export interface LocalBackend extends Backend {
  mode: "local";
  status(): Promise<LocalStatus>;
  update(): Promise<UpdateInfo>;
  /** this computer's own override of "install updates automatically" (kept locally) */
  setDeviceAutoUpdate(mode: DeviceAutoUpdate): Promise<SyncSettings>;
  /** how long the trash keeps deleted profile folders on this computer (null = forever, the default) */
  setTrashDays(days: number | null): Promise<SyncSettings>;
  /** "Update available - Install": the same as `foxsync update`; resolves with the lines it printed */
  installUpdate(): Promise<string[]>;
  localProfiles(): Promise<LocalProfile[]>;
  mappings(): Promise<LocalMapping[]>;
  localOverviewExtras(): Promise<{ local: LocalMapping[]; device_id: string }>;
  conflicts(): Promise<ConflictGroup[]>;
  profileConflicts(pid: string): Promise<Conflict[]>;
  conflictRules(): Promise<ConflictRule[]>;
  setConflictRule(kind: string, mode: "auto" | "ask"): Promise<ConflictRule[]>;
  /** make this computer's look of a profile the look on every computer */
  pushLook(logicalId: string, family?: string, onProgress?: (j: JobState) => void): Promise<{ snapshot: string; already?: boolean; applied: boolean; queued?: boolean }>;
  content(pid: string, layer: string, snapshot?: string): Promise<LayerContent>;
  awaiting(): Promise<AwaitingDevice[]>;
  keys(): Promise<KeyReport>;
  /** synced profiles deleted on the server (read only; undo is done on the website) */
  deletedProfiles(): Promise<{ id: string; name: string; deleted_at: number; remove_at?: number }[]>;
  /** POST (never GET); the answer is the only copy of the keys on the wire and is never cached or logged */
  recoveryKeys(keyId?: string): Promise<RecoveryKeyInfo[]>;
  log(): Promise<string[]>;
  // profile management (every action also exists in the CLI, see DESIGN section 20)
  profileRoots(): Promise<Record<Family, string[]>>;
  createProfile(family: string, name: string, root?: string, onProgress?: (j: JobState) => void): Promise<NewProfileResult>;
  copyProfile(logicalId: string, family: string, name: string, root?: string, onProgress?: (j: JobState) => void): Promise<NewProfileResult>;
  deleteProfile(path: string, confirm: string, onProgress?: (j: JobState) => void, alsoServer?: boolean): Promise<DeleteProfileResult>;
  /** end this computer's own pause (CLI: foxsync resume) */
  resume(): Promise<void>;
  /** "Keep as a normal profile" */
  dismissNotice(id: string): Promise<void>;
  /** "Move to trash" (refused while the browser runs) */
  trashNotice(id: string): Promise<{ name: string; trash: string }>;
  unlink(path: string): Promise<{ path: string; logical_name: string }>;
  registerProfile(path: string, name?: string): Promise<{ name: string; family: Family; path: string }>;
  trash(): Promise<TrashEntry[]>;
  restoreTrash(entry: string): Promise<RestoreTrashResult>;
  /** deletes one trashed folder for good */
  purgeTrash(entry: string): Promise<PurgeTrashResult>;
  /** deletes everything in the trash for good */
  purgeAllTrash(): Promise<PurgeTrashResult>;
  // first-run walkthrough (the same steps as foxsync enroll / unlock / link / push)
  setup(): Promise<SetupState>;
  setupStart(server?: string, name?: string): Promise<void>;
  /** a computer the server no longer accepts (revoked): a new approval code; its profiles and keys stay */
  setupAgain(): Promise<void>;
  /** a set-up computer moves to the server's new address (approved there like a new one); cancel drops it */
  setupChange(server: string): Promise<void>;
  setupCancel(): Promise<void>;
  /** go on with the account that approved this computer: the other account's profiles are unlinked here */
  setupUseAccount(): Promise<void>;
  /** removes foxsync from this computer; forget: also this computer's place in the account, its settings and keys */
  uninstall(forget: boolean): Promise<UninstallResult>;
  /** ends the local server (after an uninstall) */
  shutdown(): Promise<void>;
  setupConfirmRecovery(): Promise<void>;
  setupUnlock(recoveryKey: string): Promise<void>;
  /** trust the key the server offered whose check code was typed (the code the sharing computer shows) */
  confirmKey(code: string): Promise<{ confirmed: string[] }>;
  setupFinish(): Promise<void>;
  /** same as `foxsync install-service`: installs the automatic background service and starts it */
  enableBackgroundSync(): Promise<void>;
  setupRemoteProfiles(): Promise<{ id: string; name: string; family?: string }[]>;
  setupSync(items: SetupItem[], onProgress?: (j: JobState) => void): Promise<{ items: SetupItemResult[] }>;
  /** the agent-side "Add to browser" queue (survives a page reload; CLI: foxsync variant create) */
  queueList(): Promise<{ items: QueueItemDto[]; finished: number }>;
  queueAdd(logicalId: string, name: string, family: Family): Promise<{ queued: boolean }>;
  queueRetry(id: number): Promise<void>;
  queueRemove(id: number): Promise<void>;
  queueClear(): Promise<void>;
  /** start a job and follow it; resolves with the job's result */
  job<T = any>(path: string, body: unknown, onProgress?: (j: JobState) => void): Promise<T>;
}

export function makeRemote(): RemoteBackend {
  const get = <T,>(u: string) => http<T>("GET", u);
  const enc = encodeURIComponent;
  // relative to <origin>/app/ : api/... is the user API, api/admin/... the admin API
  const A = "api/admin/";
  const admin: AdminApi = {
    async accounts() {
      return (await get<{ accounts: AdminAccountRow[] }>(A + "accounts")).accounts;
    },
    account: (id) => get<AdminAccount>(A + `accounts/${enc(id)}`),
    async setDisabled(id, disabled) {
      await http("POST", A + `accounts/${enc(id)}/${disabled ? "disable" : "enable"}`);
    },
    async attachEmail(id, email) {
      await http("POST", A + `accounts/${enc(id)}/identities`, { email });
    },
    async detachEmail(id, email) {
      await http("DELETE", A + `accounts/${enc(id)}/identities/${enc(email)}`);
    },
    async resetVerifier(id, keyId) {
      await http("POST", A + `accounts/${enc(id)}/keys/${enc(keyId)}/verifier/reset`, {});
    },
    async setQuota(id, bytes) {
      await http("PUT", A + `accounts/${enc(id)}/quota`, { quota_bytes: bytes });
    },
    async setAccountChannel(id, channel) {
      await http("PUT", A + `accounts/${enc(id)}/update-channel`, { channel });
    },
    async setServerChannel(channel) {
      await http("PUT", A + "update-channel", { channel });
    },
    async setMinMainVersion(version) {
      await http("PUT", A + "min-main-version", { version });
    },
    async merge(target, source) {
      await http("POST", A + `accounts/${enc(target)}/merge`, { source });
    },
    async signups(status) {
      return (await get<{ signups: SignupRequest[] }>(A + "signups?status=" + status)).signups;
    },
    async approveSignup(email, opts) {
      await http("POST", A + `signups/${enc(email)}/approve`, opts);
    },
    async denySignup(email) {
      await http("POST", A + `signups/${enc(email)}/deny`);
    },
    async admins() {
      return (await get<{ admins: AdminEntry[] }>(A + "admins")).admins;
    },
    async addAdmin(email) {
      await http("POST", A + "admins", { email });
    },
    async removeAdmin(email) {
      await http("DELETE", A + `admins/${enc(email)}`);
    },
    async enrollments() {
      return (await get<{ enrollments: Enrollment[] }>(A + "enrollments")).enrollments;
    },
    async revokeDevice(id) {
      await http("DELETE", A + `devices/${enc(id)}`);
    },
    audit: (before) => get<AuditPage>(A + "audit?limit=50" + (before ? "&before=" + enc(before) : "")),
    retention: () => get<RetentionConfig>(A + "retention"),
    previewRetention: (draft) => http<RetentionPreview>("POST", A + "retention/preview", draft),
    async saveRetention(draft) {
      await http("PUT", A + "retention", draft);
    },
    cleanup: (id) => http<CleanupResult>("POST", A + `accounts/${enc(id)}/cleanup`, {}),
    updateTarget: () => get<UpdateTargetState>(A + "update-target"),
    async setUpdateTarget(version, rollback) {
      if (version === null) await http("DELETE", A + "update-target");
      else await http("PUT", A + "update-target", { version, rollback: !!rollback });
    },
  };
  return {
    mode: "remote",
    canAdmin: true,
    canRead: false,
    admin,
    session: () => get<Session>("api/session"),
    async signup() {
      await http("POST", "api/signup");
    },
    async renameAccount(name) {
      await http("PATCH", "api/account", { name });
    },
    async pendingVerifiers() {
      return (await get<{ pending: PendingVerifier[] }>("api/keys/pending-verifiers")).pending;
    },
    async acceptVerifier(keyId, deviceId, hashPrefix) {
      await http("POST", `api/keys/${enc(keyId)}/verifier/accept`, { device_id: deviceId, hash_prefix: hashPrefix });
    },
    async overview() {
      const o = await get<Overview>("api/overview");
      return { ...o, enrollments: [] };
    },
    history: (pid, layer, before) =>
      get<HistoryPage>(`api/profiles/${pid}/layers/${layer}/snapshots?limit=30${before ? "&before=" + before : ""}`),
    async rename(pid, name) {
      await http("PATCH", `api/profiles/${pid}`, { name });
    },
    previewEnrollment: (code) => http<EnrollPreview>("POST", "api/enrollments/preview", { user_code: code }),
    async approve(code) {
      await http("POST", "api/enrollments/approve", { user_code: code });
    },
    async deny(code) {
      await http("POST", "api/enrollments/deny", { user_code: code });
    },
    async revoke(id) {
      await http("DELETE", `api/devices/${id}`);
    },
    async deleteProfile(pid) {
      await http("PATCH", `api/profiles/${pid}`, { deleted: true });
    },
    async undeleteProfile(pid) {
      await http("PATCH", `api/profiles/${pid}`, { deleted: false });
    },
    async requestSync() {
      return (await http<{ sync_requested_at: number }>("POST", "api/sync-request")).sync_requested_at;
    },
    settings: () => get<SyncSettings>("api/settings"),
    setSettings: (patch) => http<SyncSettings>("PUT", "api/settings", patch),
  };
}

export function makeLocal(): LocalBackend {
  const g = <T,>(p: string) => http<T>("GET", "local-api/" + p, undefined, true);
  const p = <T,>(path: string, body: unknown) => http<T>("POST", "local-api/" + path, body, true);
  const job = async <T,>(path: string, body: unknown, onProgress?: (j: JobState) => void): Promise<T> => {
    const { job: id } = await p<{ job: string }>(path, body);
    for (;;) {
      await new Promise((r) => setTimeout(r, 400));
      const j = await g<JobState>("jobs/" + id);
      onProgress?.(j);
      if (j.state === "done") return j.result as T;
      if (j.state === "error") throw new ApiError(j.error?.code ?? "error", j.error?.message ?? "The operation failed.", 0, undefined, j.result);
    }
  };
  return {
    mode: "local",
    canAdmin: false,
    canRead: true,
    async overview() {
      // /keys refreshes the keyring from the server first, so a key shared a moment ago shows up at once
      const [r, k, st] = await Promise.all([g<{ remote: Overview; local?: LocalMapping[] | null; keys?: KeyReport | null; checked_at?: number; last_sync_at?: number }>("overview"), g<KeyReport>("keys").catch(() => null), g<LocalStatus>("status").catch(() => null)]);
      return { ...r.remote, paused: !!st?.paused, account_paused: !!st?.account_paused, notices: st?.notices ?? [], enrollments: [], local: r.local ?? [], keys: k ?? r.keys ?? null, checked_at: r.checked_at, last_sync_at: r.last_sync_at };
    },
    settings: () => g<SyncSettings>("settings"),
    setSettings: (patch) => {
      // the local API takes numbers and booleans as they are and resets as a list (JSON null means "not mentioned" there)
      const body: Record<string, unknown> = { reset: [] as string[] };
      for (const [k, v] of Object.entries(patch)) {
        if (v === null) (body.reset as string[]).push(k);
        else body[k] = v;
      }
      return job<SyncSettings>("settings", body);
    },
    profileRoots: () => g<Record<Family, string[]>>("profile-roots"),
    createProfile: (family, name, root, onProgress) => job<NewProfileResult>("profiles/create", { family, name, root: root ?? "" }, onProgress),
    copyProfile: (logicalId, family, name, root, onProgress) => job<NewProfileResult>("profiles/copy", { logical_id: logicalId, family, name, root: root ?? "" }, onProgress),
    deleteProfile: (path, confirm, onProgress, alsoServer) => job<DeleteProfileResult>("profiles/delete", { path, confirm, also_server: !!alsoServer }, onProgress),
    resume: async () => void (await job("resume", {})),
    dismissNotice: async (id) => void (await job("notices/dismiss", { id })),
    trashNotice: (id) => job<{ name: string; trash: string }>("notices/trash", { id }),
    unlink: (path) => job("unlink", { path }),
    registerProfile: (path, name) => job("profiles/register", { path, name: name ?? "" }),
    trash: () => g<TrashEntry[]>("trash"),
    restoreTrash: (entry) => job<RestoreTrashResult>("trash/restore", { entry }),
    purgeTrash: (entry) => job<PurgeTrashResult>("trash/purge", { entry }),
    purgeAllTrash: () => job<PurgeTrashResult>("trash/purge-all", {}),
    history: (pid: string, layer: string, before?: string) =>
      g<HistoryPage>(`profiles/${pid}/history?layer=${layer}&limit=30${before ? "&before=" + before : ""}`),
    async rename(pid: string, name: string) {
      await job("rename", { logical_id: pid, name });
    },
    status: () => g<LocalStatus>("status"),
    update: () => g<UpdateInfo>("update"),
    setDeviceAutoUpdate: (mode) => job<SyncSettings>("settings/device-auto-update", { mode }),
    setTrashDays: (days) => job<SyncSettings>("settings/trash-days", { days }),
    async installUpdate() {
      return (await job<{ output: string[] }>("update/install", {})).output;
    },
    async localProfiles() {
      return (await g<{ profiles: LocalProfile[] }>("local-profiles")).profiles;
    },
    async mappings() {
      return (await g<{ mappings: LocalMapping[] }>("mappings")).mappings;
    },
    async localOverviewExtras() {
      const r = await g<{ local: LocalMapping[] | null; device_id: string }>("overview");
      return { local: r.local ?? [], device_id: r.device_id };
    },
    async conflicts() {
      return (await g<{ groups: ConflictGroup[] }>("conflicts")).groups;
    },
    async conflictRules() {
      return (await g<{ rules: ConflictRule[] }>("conflict-rules")).rules;
    },
    async setConflictRule(kind: string, mode: "auto" | "ask") {
      return (await job<{ rules: ConflictRule[] }>("conflict-rules", { kind, mode })).rules;
    },
    pushLook: (logicalId, family, onProgress) => job("profiles/" + logicalId + "/look/push", { family: family ?? "" }, onProgress),
    async profileConflicts(pid: string) {
      return (await g<{ conflicts: Conflict[] }>(`profiles/${pid}/conflicts`)).conflicts;
    },
    content: (pid: string, layer: string, snapshot?: string) =>
      g<LayerContent>(`profiles/${pid}/content?layer=${layer}${snapshot ? "&snapshot=" + snapshot : ""}`),
    async awaiting() {
      return (await g<{ devices: AwaitingDevice[] }>("devices/awaiting")).devices;
    },
    keys: () => g<KeyReport>("keys"),
    deletedProfiles: async () => (await g<{ profiles: { id: string; name: string; deleted_at: number; remove_at?: number }[] }>("deleted-profiles")).profiles,
    async recoveryKeys(keyId) {
      return (await p<{ keys: RecoveryKeyInfo[] }>("recovery-key", { key_id: keyId ?? "" })).keys;
    },
    async log() {
      return (await g<{ lines: string[] }>("log")).lines;
    },
    job,
    setup: () => g<SetupState>("setup"),
    async setupStart(server, name) {
      await p("setup/start", { server: server ?? "", name: name ?? "" });
    },
    async setupAgain() {
      await p("setup/again", {});
    },
    async setupChange(server) {
      await p("setup/change-server", { server });
    },
    async setupCancel() {
      await p("setup/cancel", {});
    },
    async setupUseAccount() {
      await p("setup/use-account", {});
    },
    uninstall: (forget) => job<UninstallResult>("uninstall", { forget }),
    async shutdown() {
      await p("shutdown", {});
    },
    async setupConfirmRecovery() {
      await p("setup/recovery-confirm", {});
    },
    async setupUnlock(recoveryKey) {
      await p("setup/unlock", { recovery_key: recoveryKey });
    },
    confirmKey: (code) => p<{ confirmed: string[] }>("keys/confirm", { code }),
    async setupFinish() {
      await p("setup/finish", {});
    },
    async enableBackgroundSync() {
      await p("service/enable", {});
    },
    async setupRemoteProfiles() {
      return (await g<{ profiles: { id: string; name: string; family?: string }[] }>("setup/remote-profiles")).profiles;
    },
    setupSync: (items, onProgress) => job("setup/sync", { items }, onProgress),
    queueList: () => g("queue"),
    queueAdd: (logical_id, name, family) => p("queue", { logical_id, name, family }),
    queueRetry: async (id) => void (await p(`queue/${id}/retry`, {})),
    queueRemove: async (id) => void (await p(`queue/${id}/remove`, {})),
    queueClear: async () => void (await p("queue/clear", {})),
  };
}

export async function loadConfig(): Promise<UiConfig> {
  return http<UiConfig>("GET", "ui-config.json");
}
