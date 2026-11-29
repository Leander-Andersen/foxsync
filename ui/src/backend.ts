import type {
  AwaitingDevice,
  Conflict,
  ConflictGroup,
  HistoryPage,
  JobState,
  LayerContent,
  LocalMapping,
  LocalProfile,
  LocalStatus,
  UpdateInfo,
  Overview,
  UiConfig,
} from "./types";

/** An error with a message a person can act on. */
export class ApiError extends Error {
  constructor(
    public code: string,
    message: string,
    public status = 0,
  ) {
    super(message);
  }
}

const TOKEN_KEY = "foxsync.ui.token";

/** Move the one-run token from the URL fragment (#t=...) into sessionStorage and strip it. */
export function adoptToken(): void {
  const m = /[#&]t=([0-9a-f]{64})/.exec(location.hash);
  if (!m) return;
  try {
    sessionStorage.setItem(TOKEN_KEY, m[1]!);
  } catch {
    /* storage blocked: the token stays in memory only */
    memoryToken = m[1]!;
  }
  history.replaceState(null, "", location.pathname + location.search + "#/");
}
let memoryToken = "";
function token(): string {
  try {
    return sessionStorage.getItem(TOKEN_KEY) ?? memoryToken;
  } catch {
    return memoryToken;
  }
}

async function http<T>(method: string, url: string, body?: unknown, auth = false): Promise<T> {
  const headers: Record<string, string> = {};
  if (body !== undefined) headers["content-type"] = "application/json";
  if (auth) headers.authorization = "Bearer " + token();
  let res: Response;
  try {
    res = await fetch(url, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), cache: "no-store", credentials: "same-origin" });
  } catch {
    throw new ApiError("offline", "Cannot reach " + (auth ? "foxsync on this computer" : "the server") + ". Is it still running?");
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
    throw new ApiError(code, friendly(res.status, code), res.status);
  }
  if (data === null && text) throw new ApiError("bad_response", "The server answered with something that is not JSON. If you are behind Cloudflare Access, reload the page to sign in again.", res.status);
  return data as T;
}

function friendly(status: number, code: string): string {
  const known: Record<string, string> = {
    profile_not_found: "That profile does not exist (or was deleted).",
    device_not_found: "That device does not exist.",
    no_pending_enrollment: "No pending enrollment has that code. It may have expired (they last 15 minutes), been approved already, or been typed wrongly.",
    invalid_user_code: "That is not a valid code. Codes look like ABCD-2345.",
    unknown_snapshot: "That version no longer exists.",
    cross_site_blocked: "The request was blocked because it did not come from this page.",
    invalid_name: "Names must be 1 to 100 characters without control characters.",
  };
  if (known[code]) return known[code]!;
  if (status === 401 || status === 403) return "You are not signed in, or the session expired. Reload the page.";
  if (status === 503) return "The server is not configured for this yet (" + code + ").";
  return `The server refused the request (${status} ${code}).`;
}

export interface Backend {
  mode: "remote" | "local";
  /** canAdmin: approve, deny, revoke, delete and set heads (remote only). canRead: decrypt content (local only). */
  canAdmin: boolean;
  canRead: boolean;
  overview(): Promise<Overview>;
  history(pid: string, layer: string, before?: string): Promise<HistoryPage>;
  rename(pid: string, name: string): Promise<void>;
}

export interface RemoteBackend extends Backend {
  mode: "remote";
  approve(code: string): Promise<void>;
  deny(code: string): Promise<void>;
  revoke(id: string): Promise<void>;
  deleteProfile(pid: string): Promise<void>;
  setHead(pid: string, layer: string, snapshot: string): Promise<void>;
}

export interface LocalBackend extends Backend {
  mode: "local";
  status(): Promise<LocalStatus>;
  update(): Promise<UpdateInfo>;
  localProfiles(): Promise<LocalProfile[]>;
  mappings(): Promise<LocalMapping[]>;
  localOverviewExtras(): Promise<{ local: LocalMapping[]; device_id: string }>;
  conflicts(): Promise<ConflictGroup[]>;
  profileConflicts(pid: string): Promise<Conflict[]>;
  content(pid: string, layer: string, snapshot?: string): Promise<LayerContent>;
  awaiting(): Promise<AwaitingDevice[]>;
  log(): Promise<string[]>;
  /** start a job and follow it; resolves with the job's result */
  job<T = any>(path: string, body: unknown, onProgress?: (j: JobState) => void): Promise<T>;
}

export function makeRemote(): RemoteBackend {
  const get = <T,>(u: string) => http<T>("GET", u);
  return {
    mode: "remote",
    canAdmin: true,
    canRead: false,
    async overview() {
      const o = await get<Overview>("../api/admin/overview");
      return { ...o, enrollments: o.enrollments ?? [] };
    },
    history: (pid, layer, before) =>
      get<HistoryPage>(`../api/admin/profiles/${pid}/layers/${layer}/snapshots?limit=30${before ? "&before=" + before : ""}`),
    async rename(pid, name) {
      await http("PATCH", `../api/admin/profiles/${pid}`, { name });
    },
    async approve(code) {
      await http("POST", `../api/admin/enrollments/${encodeURIComponent(code)}/approve`, {});
    },
    async deny(code) {
      await http("POST", `../api/admin/enrollments/${encodeURIComponent(code)}/deny`, {});
    },
    async revoke(id) {
      await http("DELETE", `../api/admin/devices/${id}`);
    },
    async deleteProfile(pid) {
      await http("PATCH", `../api/admin/profiles/${pid}`, { deleted: true });
    },
    async setHead(pid, layer, snapshot) {
      await http("POST", `../api/admin/profiles/${pid}/layers/${layer}/head`, { snapshot });
    },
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
      if (j.state === "error") throw new ApiError(j.error?.code ?? "error", j.error?.message ?? "The operation failed.");
    }
  };
  return {
    mode: "local",
    canAdmin: false,
    canRead: true,
    async overview() {
      const r = await g<{ remote: Overview }>("overview");
      return { ...r.remote, enrollments: [] };
    },
    history: (pid: string, layer: string, before?: string) =>
      g<HistoryPage>(`profiles/${pid}/history?layer=${layer}&limit=30${before ? "&before=" + before : ""}`),
    async rename(pid: string, name: string) {
      await job("rename", { logical_id: pid, name });
    },
    status: () => g<LocalStatus>("status"),
    update: () => g<UpdateInfo>("update"),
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
    async profileConflicts(pid: string) {
      return (await g<{ conflicts: Conflict[] }>(`profiles/${pid}/conflicts`)).conflicts;
    },
    content: (pid: string, layer: string, snapshot?: string) =>
      g<LayerContent>(`profiles/${pid}/content?layer=${layer}${snapshot ? "&snapshot=" + snapshot : ""}`),
    async awaiting() {
      return (await g<{ devices: AwaitingDevice[] }>("devices/awaiting")).devices;
    },
    async log() {
      return (await g<{ lines: string[] }>("log")).lines;
    },
    job,
  };
}

export async function loadConfig(): Promise<UiConfig> {
  return http<UiConfig>("GET", "ui-config.json");
}
