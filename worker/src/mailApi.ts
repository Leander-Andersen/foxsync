// smtp2go's HTTP API as a second way of sending, behind the same `Sender` as SMTP (DESIGN section 98, where their
// documentation is named). The host comes from a fixed list: nothing an administrator types chooses where the key goes.
// What smtp2go answers is only read to choose one of the classes of smtp.ts; it is never passed on or logged.
import { devBypassEnabled } from "./access";
import {
  MAX_FROM_NAME,
  MAX_PER_CONNECTION,
  MAX_SUBJECT,
  MAX_TEXT,
  MailInputError,
  address,
  clean,
  type Delivery,
  type MailErrorClass,
  type Options,
  type Outgoing,
  type SendResult,
} from "./smtp";

export const REGIONS = {
  eu: "https://eu-api.smtp2go.com",
  eu2: "https://eu2-api.smtp2go.com",
  us: "https://us-api.smtp2go.com",
  au: "https://au-api.smtp2go.com",
  global: "https://api.smtp2go.com",
} as const;
export type Region = keyof typeof REGIONS;
export const DEFAULT_REGION: Region = "eu";
export const isRegion = (v: unknown): v is Region => typeof v === "string" && Object.hasOwn(REGIONS, v);

export const API_KEY = /^api-[A-Za-z0-9]{16,100}$/;
const SEND_PATH = "/v3/email/send";
export const REQUEST_MS = 15_000;
const MAX_ANSWER = 64 * 1024;
const MIN_LEFT_MS = 3000;

let fetcher: typeof fetch = (input, init) => fetch(input, init);
/** Tests only: a made-up smtp2go (null: the real fetch again). */
export function setMailFetchForTests(f: typeof fetch | null): void {
  fetcher = f ?? ((input, init) => fetch(input, init));
}

/**
 * The address the request goes to. A local test server (`wrangler dev` with the development sign-in) can be sent to a
 * made-up smtp2go on this machine with MAIL_API_TEST_URL; a deployment never looks at it.
 */
export function sendUrl(env: Env, region: Region): string {
  const test = env.MAIL_API_TEST_URL;
  if (test && devBypassEnabled(env) && /^http:\/\/127\.0\.0\.1:\d{1,5}$/.test(test)) return test + SEND_PATH;
  return REGIONS[region] + SEND_PATH;
}

export interface ApiAccount {
  url: string;
  key: string;
  from_name: string;
  from_address: string;
}

/** What one request came to. `scope`: "mail" is about this mail only, "server" holds or stops the whole queue. */
type Outcome = { ok: true } | { ok: false; scope: "mail" | "server" | "unsure"; error: MailErrorClass; code?: number; temporary: boolean };

const server = (error: MailErrorClass, code: number | undefined, temporary: boolean): Outcome => ({ ok: false, scope: "server", error, ...(code === undefined ? {} : { code }), temporary });
/** It may have been taken, or it may be this mail that cannot go: it is charged a try, and the queue waits. */
const unsure = (error: MailErrorClass, code: number | undefined): Outcome => ({ ok: false, scope: "unsure", error, ...(code === undefined ? {} : { code }), temporary: true });

async function readCapped(res: Response): Promise<string> {
  const reader = res.body?.getReader();
  if (!reader) return "";
  const decoder = new TextDecoder();
  let text = "";
  let size = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) return text + decoder.decode();
    size += value.length;
    if (size > MAX_ANSWER) {
      await reader.cancel();
      return "";
    }
    text += decoder.decode(value, { stream: true });
  }
}

const object = (v: unknown): Record<string, unknown> => (typeof v === "object" && v !== null && !Array.isArray(v) ? (v as Record<string, unknown>) : {});

/** The answer as their documentation describes it; anything else is not a success. */
export function judge(status: number, body: string): Outcome {
  let top: Record<string, unknown> = {};
  try {
    top = object(JSON.parse(body));
  } catch {
    /* not JSON */
  }
  const data = object(top.data);
  const failures = Array.isArray(data.failures) ? data.failures : [];
  const field = object(data.field_validation_errors ?? top.field_validation_errors).fieldname;
  // without addresses: "quota@example.org" must not read as a limit
  const words = JSON.stringify([data.error_code, data.error, top.error_code, top.error, data.field_validation_errors, failures])
    .replace(/[^\s"'<>,;:]+@[^\s"'<>,;:]+/g, "")
    .toLowerCase();

  if (status === 200) {
    const refused = (typeof data.failed === "number" && data.failed > 0) || data.succeeded === 0 || failures.length > 0;
    if (!refused && ((typeof data.succeeded === "number" && data.succeeded > 0) || typeof data.email_id === "string")) return { ok: true };
    if (!refused) return unsure("protocol", status);
  }
  if (status === 401 || status === 403 || field === "api_key" || /endpoint_permission_denied|do not have permission|api[ _-]?key[^"]{0,30}(invalid|disabled|not found)/.test(words))
    return server("login", status, false);
  if (status === 429 || /rate[ _-]?limit|quota|allowance|limit[^"]{0,20}(exceeded|reached)|exceeded[^"]{0,40}limit/.test(words)) return server("limit", status, true);
  if (field === "sender" || /(sender|from address|domain)[^"]{0,60}(not (been )?verified|unverified)|(unverified|not verified)[^"]{0,30}(sender|from|domain)|non_validating_sender/.test(words))
    return server("sender_refused", status, false);
  if (status >= 500) return server("refused", status, true);
  // a redirect is never followed: the key would go along
  if ((status >= 300 && status < 400) || status === 404) return server("protocol", status, true);
  if (status === 200 || field === "to") return { ok: false, scope: "mail", error: "recipient_refused", code: status, temporary: false };
  return unsure("protocol", status);
}

/** `Name <address>`, with nothing in the name that could name a second address. */
function senderField(name: string, from: string): string {
  const shown = name.replace(/["\\<>,;]/g, " ").trim();
  return shown === "" ? from : `"${shown}" <${from}>`;
}

async function post(a: ApiAccount, mail: { to: string; subject: string; text: string }, ms: number): Promise<Outcome> {
  try {
    const res = await fetcher(a.url, {
      method: "POST",
      redirect: "manual",
      signal: AbortSignal.timeout(ms),
      headers: { "content-type": "application/json", accept: "application/json", "x-smtp2go-api-key": a.key },
      body: JSON.stringify({
        sender: senderField(a.from_name, a.from_address),
        to: [mail.to],
        subject: mail.subject,
        text_body: mail.text,
        custom_headers: [{ header: "Auto-Submitted", value: "auto-generated" }],
        // with fastaccept the answer would not say whether the mail was taken
        fastaccept: false,
      }),
    });
    return judge(res.status, await readCapped(res));
  } catch (e) {
    // out of time: smtp2go may have the mail. Otherwise no connection was made.
    const name = e instanceof Error || e instanceof DOMException ? e.name : "";
    return name === "TimeoutError" || name === "AbortError" ? unsure("timeout", undefined) : server("refused", undefined, true);
  }
}

/** The same contract as smtp.ts `deliver`: one result per mail, each reported before the next request. */
export async function deliverApi(a: ApiAccount, mails: Outgoing[], o: Options = {}): Promise<Delivery> {
  if (mails.length > MAX_PER_CONNECTION) throw new Error("too many mails at once");
  const from = address(a.from_address, "from_address");
  const fromName = clean(a.from_name, "from_name", MAX_FROM_NAME).trim();
  const account = { ...a, from_address: from, from_name: fromName };
  const deadline = Math.min(o.until ?? Infinity, Date.now() + (o.sessionMs ?? 60_000));
  const results: SendResult[] = [];
  let failure: Delivery["failure"] = null;
  const set = async (i: number, r: Omit<SendResult, "to">, beforeAny = false) => {
    results[i] = { to: mails[i]!.to, ...r };
    await o.onResult?.(i, results[i]!, beforeAny);
  };
  for (const [i, m] of mails.entries()) {
    if (failure || deadline - Date.now() < MIN_LEFT_MS) {
      await set(i, { ok: false, ...(failure ?? { error: "timeout" as const }), untried: true });
      continue;
    }
    let mail: { to: string; subject: string; text: string };
    try {
      mail = { to: address(m.to, "to"), subject: clean(m.subject, "subject", MAX_SUBJECT), text: m.text };
      if (typeof mail.text !== "string" || mail.text.length > MAX_TEXT) throw new MailInputError("text");
    } catch (e) {
      if (!(e instanceof MailInputError)) throw e;
      await set(i, { ok: false, error: e.field === "to" ? "recipient_refused" : "protocol" });
      continue;
    }
    const r = await post(account, mail, Math.max(Math.min(o.answerMs ?? REQUEST_MS, deadline - Date.now()), 1));
    if (r.ok) {
      await set(i, { ok: true });
      continue;
    }
    const what = { error: r.error, ...(r.code === undefined ? {} : { code: r.code }) };
    if (r.scope !== "mail") failure = what;
    await set(i, { ok: false, ...what, temporary: r.temporary, ...(r.scope === "unsure" ? { hold: true } : {}) }, r.scope === "server");
  }
  return { results, failure };
}

/** What the administrator reads: what happened and what to do. Fixed texts only. */
export function apiErrorText(error: MailErrorClass, code: number | undefined): string {
  const c = code === undefined ? "" : ` (code ${code})`;
  switch (error) {
    case "login":
      return `smtp2go refused the API key${c}. Check that it is copied completely, is not disabled, and is allowed to send mail (/email/send).`;
    case "sender_refused":
      return `smtp2go refused the sender address${c}. Verify its domain, or the address, at smtp2go under Sending, Verified Senders.`;
    case "recipient_refused":
      return `smtp2go did not take the mail for this address${c}. Check the address, and at smtp2go whether it is suppressed or restricted.`;
    case "limit":
      return `A limit at smtp2go is reached${c}. Nothing has to be done: it is tried again. To send more, lower “Mails an hour” or raise the limit at smtp2go.`;
    case "refused":
    case "dns":
    case "tls":
      return `smtp2go could not be reached${c}. Try again later, or choose another region.`;
    case "timeout":
      return "smtp2go did not answer in time. Try again later, or choose another region.";
    default:
      return `smtp2go answered in an unexpected way${c}. Try again later, and look under Reports, Activity at smtp2go.`;
  }
}
