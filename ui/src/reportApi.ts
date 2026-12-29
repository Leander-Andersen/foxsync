import { http } from "./backend";
import type { ShownError } from "./reportOpen";

export interface ReportInfo {
  connected: boolean;
  about: string[];
  /** a report waits to be sent */
  kept: boolean;
}
export interface ReportDraft {
  id: number;
  /** exactly the bytes that are sent */
  text: string;
  file_name: string;
}
export interface ReportForm {
  words: string;
  when: string;
  about: string;
  omit_names: boolean;
  error?: ShownError;
}

/** The program's own routes: they exist in the local window only. */
export const reportApi = {
  info: () => http<ReportInfo>("GET", "local-api/report", undefined, true),
  preview: (f: ReportForm) => http<ReportDraft>("POST", "local-api/report/preview", f, true),
  send: (b: { id?: number; kept?: boolean }) => http<{ number: string }>("POST", "local-api/report/send", b, true),
  keep: (b: { id?: number; drop?: boolean }) => http<unknown>("POST", "local-api/report/keep", b, true),
};
