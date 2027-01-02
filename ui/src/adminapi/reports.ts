import { A, enc, type Call } from "./http";

// ---- problem reports (design section 122) ----
export interface ReportRow {
  number: string;
  at: number;
  account: string;
  device: string;
  version: string;
  /** the first words of what the person wrote */
  words: string;
  done: boolean;
}

export interface ReportsApi {
  problemReports(): Promise<{ reports: ReportRow[]; mail: boolean; mail_ready: boolean }>;
  problemReport(number: string): Promise<{ report: ReportRow; body: string }>;
  reportDone(number: string, done: boolean): Promise<unknown>;
  reportDelete(number: string): Promise<unknown>;
  reportMail(mail: boolean): Promise<unknown>;
}

export function reportsApi({ get, http }: Call): ReportsApi {
  return {
    problemReports: () => get(A + "reports"),
    problemReport: (n) => get(A + "reports/" + enc(n)),
    reportDone: (n, done) => http("POST", A + "reports/" + enc(n) + "/done", { done }),
    reportDelete: (n) => http("DELETE", A + "reports/" + enc(n)),
    reportMail: (mail) => http("PUT", A + "report-mail", { mail }),
  };
}
