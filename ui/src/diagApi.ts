// The diagnostics module's requests (DESIGN section 101): the same on the website and in the local app.
import { ApiError, http } from "./backend";
import type { DiagCounts, DiagStep } from "./diagWords";
import { isLocal } from "./store";

export interface DiagStatus {
  /** false: the server has no diagnostics, and nothing is asked or shown */
  available: boolean;
  server_on: boolean;
  choice: "on" | "off" | "";
  /** false: an older server, which knows only on and off */
  levels: boolean;
  level: DiagLevel | "";
  /** "detailed" holds until then (unix ms); 0 when it does not */
  detail_until: number;
  /** an administrator asked for "detailed" (unix ms); 0 when nothing is asked */
  detail_request: number;
  /** local app: the last events exactly as they were sent from this computer */
  sent: unknown[];
}

export type DiagLevel = "off" | "errors" | "detailed";

export type { DiagCounts, DiagStep };

export interface DiagAccount {
  id: string;
  name: string;
  email: string;
  level: DiagLevel | "";
  until: number;
  asked: number;
  /** the administrator's own account: chosen in Settings, not asked for */
  me: boolean;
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
  steps: DiagStep[];
  accounts: DiagAccount[];
}

const NONE: DiagStatus = { available: false, server_on: false, choice: "", levels: false, level: "", detail_until: 0, detail_request: 0, sent: [] };

type Raw = Partial<Omit<DiagStatus, "choice" | "level">> & { server_on: boolean; choice: string | null; level?: string };

function normal(v: Raw): DiagStatus {
  const choice = v.choice === "on" || v.choice === "off" ? v.choice : "";
  const level = v.level === "off" || v.level === "errors" || v.level === "detailed" ? v.level : choice === "on" ? "errors" : choice;
  return {
    available: v.available ?? true,
    server_on: !!v.server_on,
    choice,
    levels: !!v.levels,
    level,
    detail_until: v.detail_until ?? 0,
    detail_request: v.detail_request ?? 0,
    sent: v.sent ?? [],
  };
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

const put = async (body: { on?: boolean; detailed?: boolean; decline?: boolean }): Promise<DiagStatus> =>
  normal(await (isLocal() ? http<any>("PUT", "/local-api/diag/choice", body, true) : http<any>("PUT", "api/diag/choice", body)));

export const diagChoose = (on: boolean) => put({ on });
export const diagLevel = (level: DiagLevel) => put({ on: level !== "off", detailed: level === "detailed" });
/** No to the administrator's question; the answer stays as it is. */
export const diagDecline = () => put({ decline: true });

export const diagAdmin = {
  view: (filter: Record<string, string>) => {
    const q = new URLSearchParams(Object.entries(filter).filter(([, v]) => v)).toString();
    return http<DiagAdmin>("GET", "api/admin/diag" + (q ? "?" + q : ""));
  },
  setServer: (on: boolean) => http<{ server_on: boolean }>("PUT", "api/admin/diag", { on }),
  ask: (account_id: string, ask: boolean) => http<{ asked: boolean }>("PUT", "api/admin/diag/request", { account_id, ask }),
};
