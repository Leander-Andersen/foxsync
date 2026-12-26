// The one place the invitations reach the mail client (DESIGN section 100). Until the mail settings and the SMTP client
// (section 98) are part of this build, nothing is sent: replace the two lines below the type with
//   export { sendMail } from "./mail";

export type SendMail = (env: Env, mails: { to: string; subject: string; text: string }[]) => Promise<{ to: string; ok: boolean; error?: string; code?: number }[]>;

export const sendMail: SendMail = async (_env, mails) => mails.map((m) => ({ to: m.to, ok: false, error: "not_configured" }));
