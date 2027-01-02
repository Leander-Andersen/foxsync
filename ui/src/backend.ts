import type { OwnDeletion } from "./types";
import type {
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
  LocalHealth,
  LocalProfile,
  LocalStatus,
  SetupItem,
  PendingVerifier,
  QueueItemDto,
  SetupItemResult,
  SetupState,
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
  UiConfig,
  UpdateInfo,
  RepairPoint,
} from "./types";
import { friendlyError } from "./errors";
import { adminApi, type AdminApi } from "./adminapi";
import type { ReportRow } from "./adminapi/reports";

export type { AdminApi };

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
  const go = /[#&]go=(\/[A-Za-z0-9/_?=.:-]*)/.exec(location.hash);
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
        : method === "GET"
          ? "Cannot reach the server. Check your connection, then reload the page (that also signs you in again)."
          : "No connection to the server. Nothing was changed. Check your connection and press the button again.",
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
    // the computer-wide program only installs: its page goes to the question that does
    if (data?.error?.code === "not_installed") location.hash = "#/connect-to";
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
  /** give a computer of the account another name */
  renameDevice(id: string, name: string): Promise<void>;
  /** account-wide sync settings (push / check intervals, pause), the same values in both modes */
  settings(): Promise<SyncSettings>;
  setSettings(patch: Record<string, unknown>): Promise<SyncSettings>;
  /** the privacy notice (design section 113): the current version and the one this account says it has read */
  privacy(): Promise<PrivacyState>;
  /** the problem reports this account sent (design section 122) */
  reports(): Promise<{ reports: ReportRow[] }>;
  privacySeen(version: number): Promise<PrivacyState>;
  /** everything the server holds about the account, as a file */
  exportData(): Promise<Blob>;
  /** deleting one's own account (design section 117): website only; null in the local app */
  ownDeletion(): Promise<OwnDeletion | null>;
  /** mails the signed-in person the code that deleting asks for */
  sendDeletionCode(): Promise<unknown>;
  deleteOwnAccount(confirm: string, code: string): Promise<unknown>;
  selfDeletion(): Promise<{ allowed: boolean; mail: boolean }>;
  setSelfDeletion(allowed: boolean): Promise<{ allowed: boolean; mail: boolean }>;
  /** who is responsible for the server (administrators, website) */
  privacyAdmin(): Promise<PrivacyWho>;
  setPrivacyAdmin(who: PrivacyWho): Promise<PrivacyWho>;
}

export interface PrivacyState {
  version: number;
  seen: number | null;
  seen_at?: number | null;
  url: string;
}
export interface PrivacyWho {
  name: string;
  contact: string;
  address: string;
  country: string;
  set: boolean;
}

export interface ConnectInfo {
  /** host is the address an administrator set */
  admin?: boolean;
  /** the end of host that says whose it is */
  domain?: string;
  /** host has parts in another alphabet (xn--) */
  punycode?: boolean;
  /** why Connect repairs the person's own foxsync */
  repair?: string;
  state: "ask" | "same" | "other" | "policy" | "bad";
  host?: string;
  current?: string;
  install: boolean;
}
export interface UninstallResult {
  done: string[];
  notes: string[];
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
  /** Browsers installed in a way foxsync cannot read. */
  unreadableBrowsers(): Promise<{ browser: string; why: string }[]>;
  createProfile(family: string, name: string, root?: string, onProgress?: (j: JobState) => void): Promise<NewProfileResult>;
  copyProfile(logicalId: string, family: string, name: string, root?: string, onProgress?: (j: JobState) => void): Promise<NewProfileResult>;
  setStoreAuto(path: string, on: boolean): Promise<unknown>;
  setOtherHistory(path: string, on: boolean): Promise<unknown>;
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
  /** what the page of a foxsync:// link shows; asking changes and contacts nothing */
  connectInfo(server: string, bad: boolean): Promise<ConnectInfo>;
  /** where foxsync is installed for everybody only: install it for this person from the confirmed server */
  connectInstall(server: string, onProgress?: (j: JobState) => void): Promise<void>;
  /** same as `foxsync install-service`: installs the automatic background service and starts it */
  enableBackgroundSync(): Promise<void>;
  setSignIn(on: boolean): Promise<void>;
  health(): Promise<LocalHealth>;
  /** on Linux and macOS the answer also says what each point came to (`points`) */
  repair(onProgress?: (j: JobState) => void): Promise<LocalHealth & { points?: RepairPoint[] }>;
  computer(): Promise<{ installed: boolean; package: boolean }>;
  setupRemoteProfiles(): Promise<{ id: string; name: string; family?: string; browser?: string }[]>;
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
  const admin = adminApi({ get, http });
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
    async renameDevice(id, name) {
      await http("PATCH", `api/devices/${enc(id)}`, { name });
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
    reports: () => get<{ reports: ReportRow[] }>("api/reports"),
    privacy: () => get<PrivacyState>("api/privacy"),
    privacySeen: (version) => http<PrivacyState>("POST", "api/privacy/seen", { version }),
    async exportData() {
      const r = await fetch("api/export", { credentials: "same-origin", cache: "no-store" });
      if (!r.ok) throw new Error("The server did not make the file. Try again.");
      return r.blob();
    },
    ownDeletion: () => get<OwnDeletion>("api/account/deletion"),
    sendDeletionCode: () => http<unknown>("POST", "api/account/delete-code", {}),
    deleteOwnAccount: (confirm, code) => http<unknown>("POST", "api/account/delete", { confirm, code }),
    selfDeletion: () => get<{ allowed: boolean; mail: boolean }>("api/admin/self-delete"),
    setSelfDeletion: (allowed) => http<{ allowed: boolean; mail: boolean }>("PUT", "api/admin/self-delete", { allowed }),
    privacyAdmin: () => get<PrivacyWho>("api/admin/privacy"),
    setPrivacyAdmin: (w) => http<PrivacyWho>("PUT", "api/admin/privacy", { name: w.name, contact: w.contact, address: w.address, country: w.country }),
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
      return { ...r.remote, paused: !!st?.paused, account_paused: !!st?.account_paused, device_id: st?.device_id, notices: st?.notices ?? [], enrollments: [], local: r.local ?? [], keys: k ?? r.keys ?? null, checked_at: r.checked_at, last_sync_at: r.last_sync_at };
    },
    reports: () => g<{ reports: ReportRow[] }>("reports"),
    privacy: () => g<PrivacyState>("privacy"),
    privacySeen: (version) => p<PrivacyState>("privacy/seen", { version }),
    async exportData() {
      const r = await fetch("/local-api/export", { headers: { authorization: "Bearer " + token() }, cache: "no-store", credentials: "same-origin" });
      if (!r.ok) throw new Error("The server did not make the file. Try again.");
      return r.blob();
    },
    ownDeletion: () => Promise.resolve(null),
    sendDeletionCode: () => Promise.reject(new Error("Delete your account on the website of your server.")),
    deleteOwnAccount: () => Promise.reject(new Error("Delete your account on the website of your server.")),
    selfDeletion: () => Promise.reject(new Error("This is set on the website of your server.")),
    setSelfDeletion: () => Promise.reject(new Error("This is set on the website of your server.")),
    privacyAdmin: () => Promise.reject(new Error("This is set on the website of your server.")),
    setPrivacyAdmin: () => Promise.reject(new Error("This is set on the website of your server.")),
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
    unreadableBrowsers: () => g<{ browser: string; why: string }[]>("unreadable-browsers"),
    setOtherHistory: (path, on) => job<Record<string, never>>("profiles/other-history", { path, on }),
    setStoreAuto: (path, on) => job<Record<string, never>>("profiles/store-auto", { path, on }),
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
    health: () => g<LocalHealth>("health"),
    repair: (onProgress) => job<LocalHealth & { points?: RepairPoint[] }>("repair", {}, onProgress),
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
    async renameDevice(id, name) {
      await job("devices/rename", { device_id: id, name });
    },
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
    computer: () => g<{ installed: boolean; package: boolean }>("computer"),
    connectInfo: (server, bad) => g<ConnectInfo>("connect-to?server=" + encodeURIComponent(server) + (bad ? "&bad=1" : "")),
    async connectInstall(server, onProgress) {
      await job("connect-to/install", { server }, onProgress);
    },
    async setSignIn(on) {
      await p("signin", { on });
    },
    async enableBackgroundSync() {
      await p("service/enable", {});
    },
    async setupRemoteProfiles() {
      return (await g<{ profiles: { id: string; name: string; family?: string; browser?: string }[] }>("setup/remote-profiles")).profiles;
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
