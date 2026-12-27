import { A, type Call } from "./http";

export interface MailProblem {
  error: string;
  smtp_code: number | null;
  /** what happened and what to do, in the server's words */
  message: string;
}
export interface MailState {
  configured: boolean;
  host: string;
  port: number;
  username: string;
  has_password: boolean;
  /** SETTINGS_KEY was changed: the saved password cannot be read any more */
  password_needed: boolean;
  from_name: string;
  from_address: string;
  per_minute: number;
  per_hour: number;
  per_day: number;
  last_test: { at: number; ok: boolean; error: string | null; smtp_code: number | null; message: string | null } | null;
  queue: { waiting: number; failed: number; stopped: MailProblem | null; held?: (MailProblem & { until: number }) | null };
  secret_missing: boolean;
}
export interface MailSettings {
  host: string;
  port: number;
  username: string;
  /** left out: keep the saved one */
  password?: string;
  from_name: string;
  from_address: string;
  per_hour: number;
}
export interface MailTest {
  ok: boolean;
  error: string | null;
  smtp_code: number | null;
  message: string | null;
  to: string;
}

export interface SettingsKeyState {
  state: "ok" | "no_settings_key" | "invalid_settings_key";
  /** a key is there, but the saved mail password was locked with a different one */
  password_locked_with_another: boolean;
}

export interface MailApi {
  settingsKey(): Promise<SettingsKeyState>;
  mail(): Promise<MailState>;
  saveMail(s: MailSettings): Promise<MailState>;
  testMail(): Promise<MailTest>;
  removeMail(): Promise<void>;
}

export function mailApi(c: Call): MailApi {
  return {
    settingsKey: () => c.get<SettingsKeyState>(A + "settings-key"),
    mail: () => c.get<MailState>(A + "mail"),
    saveMail: (s) => c.http<MailState>("PUT", A + "mail", s),
    testMail: () => c.http<MailTest>("POST", A + "mail/test", {}),
    removeMail: () => c.http("DELETE", A + "mail"),
  };
}
