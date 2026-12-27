// The diagnostics module's requests (DESIGN section 101): the same on the website and in the local app.
import { ApiError, http } from "./backend";
import { isLocal } from "./store";

export interface DiagStatus {
  /** false: the server has no diagnostics, and nothing is asked or shown */
  available: boolean;
  server_on: boolean;
  choice: "on" | "off" | "";
  /** local app: the last events exactly as they were sent from this computer */
  sent: unknown[];
}

export interface DiagEvent {
  device_id: string;
  computer: string;
  account: string;
  at: number;
  version: string;
  os: string;
  os_version: string;
  arch: string;
  browser: string;
  step: string;
  code: string;
  kind: string;
  count: number;
  duration_ms: number;
  files: number;
  bytes: number;
  memory_mb: number;
}

export interface DiagAdmin {
  server_on: boolean;
  groups: { step: string; code: string; computers: number; count: number; versions: string[]; version_count: number; first: number; last: number }[];
  events: DiagEvent[];
  computers: { id: string; name: string; account: string }[];
  versions: string[];
}

const NONE: DiagStatus = { available: false, server_on: false, choice: "", sent: [] };

function normal(v: { available?: boolean; server_on: boolean; choice: string | null; sent?: unknown[] }): DiagStatus {
  return { available: v.available ?? true, server_on: !!v.server_on, choice: v.choice === "on" || v.choice === "off" ? v.choice : "", sent: v.sent ?? [] };
}

// a server without the module says so in ui-config.json: asking its routes would only put a 404 in the browser's console
let module_: Promise<boolean> | null = null;
function hasModule(): Promise<boolean> {
  module_ ??= http<{ diag?: boolean }>("GET", "ui-config.json").then(
    (c) => !!c.diag,
    () => ((module_ = null), false),
  );
  return module_;
}

export async function diagStatus(): Promise<DiagStatus> {
  if (!isLocal() && !(await hasModule())) return NONE;
  try {
    return normal(await (isLocal() ? http<any>("GET", "/local-api/diag", undefined, true) : http<any>("GET", "api/diag")));
  } catch (e) {
    if (e instanceof ApiError && e.status === 404) return NONE;
    throw e;
  }
}

export async function diagChoose(on: boolean): Promise<DiagStatus> {
  return normal(await (isLocal() ? http<any>("PUT", "/local-api/diag/choice", { on }, true) : http<any>("PUT", "api/diag/choice", { on })));
}

export const diagAdmin = {
  view: (filter: Record<string, string>) => {
    const q = new URLSearchParams(Object.entries(filter).filter(([, v]) => v)).toString();
    return http<DiagAdmin>("GET", "api/admin/diag" + (q ? "?" + q : ""));
  },
  setServer: (on: boolean) => http<{ server_on: boolean }>("PUT", "api/admin/diag", { on }),
};
