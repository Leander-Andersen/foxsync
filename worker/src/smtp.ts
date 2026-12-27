// The SMTP client and what a mail looks like (DESIGN section 98). No imports from the Workers runtime: the connection is
// given as a Conn, so the tests hold a written conversation instead of a socket.
//
// Nothing is ever sent without TLS: port 465 is TLS from the start, port 587 must offer STARTTLS. What the other side
// says is never passed on: an error is one of a few classes and the three-digit code.

export type MailErrorClass =
  | "dns"
  | "refused"
  | "timeout"
  | "tls"
  | "no_starttls"
  | "login"
  | "sender_refused"
  | "recipient_refused"
  /** the provider takes no more for now (mailApi.ts) */
  | "limit"
  | "protocol";

export interface Conn {
  /** resolves when the connection (and on 465 the TLS handshake) stands */
  opened(): Promise<void>;
  /** the next bytes, or null when the other side has closed */
  read(): Promise<Uint8Array | null>;
  write(data: Uint8Array): Promise<void>;
  startTls(): Promise<void>;
  close(): Promise<void>;
}
/** `tls`: encrypted from the start; otherwise plain until startTls(). */
export type Transport = (host: string, port: number, tls: boolean) => Conn;

export interface Server {
  host: string;
  port: number;
  username: string;
  password: string;
  from_name: string;
  from_address: string;
}
export interface Outgoing {
  to: string;
  subject: string;
  text: string;
}
export interface SendResult {
  to: string;
  ok: boolean;
  error?: MailErrorClass;
  code?: number;
  /** never handed to the server: the session ended before its turn */
  untried?: boolean;
  /** says whether it is worth another try, where the code does not (mailApi.ts, whose codes are HTTP's) */
  temporary?: boolean;
  /** the mail loses this try and the queue waits as if the server could not be reached (mailApi.ts) */
  hold?: boolean;
}

export const PORTS = [465, 587] as const;
export const MAX_PER_CONNECTION = 10;
export const ANSWER_MS = 15_000;
export const SESSION_MS = 60_000;
export const MAX_LINE_BYTES = 1000;
export const MAX_REPLY_LINES = 50;
export const MAX_SUBJECT = 200;
export const MAX_TEXT = 20_000;
export const MAX_FROM_NAME = 100;
const MIN_LEFT_MS = 3000;
const QUIT_MS = 2000;

// ---- values that reach a command or a header ----

export class MailInputError extends Error {
  constructor(public field: string) {
    super("invalid " + field);
  }
}

// C0, DEL, C1, the Unicode line separators and unpaired surrogates
const UNSAFE = /[\u0000-\u001f\u007f-\u009f\u2028\u2029\ud800-\udfff]/u;

/** The one check every value passes before a command or a header is built from it. */
export function clean(value: unknown, field: string, max: number): string {
  if (typeof value !== "string" || value.length > max || UNSAFE.test(value)) throw new MailInputError(field);
  return value;
}

const ADDRESS = /^[A-Za-z0-9.!#$%&'*+/=?^_`{|}~-]{1,64}@[A-Za-z0-9-]{1,63}(\.[A-Za-z0-9-]{1,63})+$/;

/** One plain address: ASCII, at most 254 characters, no spaces, quotes, commas or angle brackets. */
export function address(value: unknown, field: string): string {
  const s = clean(value, field, 254);
  if (!ADDRESS.test(s)) throw new MailInputError(field);
  return s;
}

const LOCAL_SUFFIXES = ["localhost", "local", "internal", "lan", "home", "home.arpa", "arpa", "intranet", "corp", "localdomain", "onion"];

/**
 * A mail server's name as an administrator may type it: a public DNS name. No IP address in any notation (the last part
 * must be letters), no local names, not this server's own name. Returns it in lower case, or null. Private addresses
 * behind a public name are refused by Cloudflare when connecting.
 */
export function validHost(raw: unknown, ownHost: string): string | null {
  if (typeof raw !== "string") return null;
  const h = raw.trim().toLowerCase().replace(/\.$/, "");
  if (h.length < 4 || h.length > 253) return null;
  const labels = h.split(".");
  if (labels.length < 2 || !labels.every((l) => /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(l))) return null;
  if (!/^([a-z]{2,}|xn--[a-z0-9-]+)$/.test(labels[labels.length - 1]!)) return null;
  if (LOCAL_SUFFIXES.some((s) => h === s || h.endsWith("." + s))) return null;
  if (h === ownHost.toLowerCase().replace(/\.$/, "")) return null;
  return h;
}

// ---- the message ----

const enc = new TextEncoder();

function base64(bytes: Uint8Array): string {
  let s = "";
  for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(s);
}
const b64 = (s: string) => base64(enc.encode(s));

// an encoded word of at most 64 characters: 39 bytes of UTF-8, never splitting a character
const WORD_BYTES = 39;
function encodedWords(s: string): string {
  const words: string[] = [];
  let part = "";
  let size = 0;
  for (const ch of s) {
    const n = enc.encode(ch).length;
    if (size + n > WORD_BYTES) {
      words.push(part);
      part = "";
      size = 0;
    }
    part += ch;
    size += n;
  }
  words.push(part);
  return words.map((w) => `=?UTF-8?B?${b64(w)}?=`).join("\r\n ");
}

const PRINTABLE = /^[\x20-\x7e]*$/;
const PHRASE = /^[A-Za-z0-9 !#$%&'*+/=?^_`{|}~-]*$/;
const asIs = (s: string, ok: RegExp) => ok.test(s) && s.length <= 60 && !s.includes("=?");

const DAYS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
export function mailDate(t: number): string {
  const d = new Date(t);
  const two = (n: number) => String(n).padStart(2, "0");
  return `${DAYS[d.getUTCDay()]}, ${two(d.getUTCDate())} ${MONTHS[d.getUTCMonth()]} ${d.getUTCFullYear()} ${two(d.getUTCHours())}:${two(d.getUTCMinutes())}:${two(d.getUTCSeconds())} +0000`;
}

/** Headers and body, every line ending in CRLF. Plain text, UTF-8 in base64. */
export function buildMessage(from: { from_name: string; from_address: string }, mail: Outgoing, now: number, id: string = crypto.randomUUID()): string {
  const sender = address(from.from_address, "from_address");
  const name = clean(from.from_name, "from_name", MAX_FROM_NAME).trim();
  const to = address(mail.to, "to");
  const subject = clean(mail.subject, "subject", MAX_SUBJECT);
  if (typeof mail.text !== "string" || mail.text.length > MAX_TEXT) throw new MailInputError("text");
  const body = b64(mail.text.replace(/\r\n?|\n/g, "\r\n"));
  const shownName = name === "" ? "" : asIs(name, PHRASE) ? name : encodedWords(name);
  const headers = [
    `Date: ${mailDate(now)}`,
    shownName === "" ? `From: <${sender}>` : `From: ${shownName}\r\n <${sender}>`,
    `To: <${to}>`,
    `Message-ID: <${id}@${sender.slice(sender.indexOf("@") + 1)}>`,
    `Subject: ${asIs(subject, PRINTABLE) ? subject : encodedWords(subject)}`,
    "MIME-Version: 1.0",
    "Content-Type: text/plain; charset=utf-8",
    "Content-Transfer-Encoding: base64",
    "Auto-Submitted: auto-generated",
  ];
  return headers.join("\r\n") + "\r\n\r\n" + (body.match(/.{1,76}/g) ?? []).map((l) => l + "\r\n").join("");
}

/** RFC 5321 4.5.2: a line that starts with a dot gets one more. */
export function dotStuff(data: string): string {
  return data.replace(/(^|\r\n)\./g, "$1..");
}

// ---- the conversation ----

class SmtpError extends Error {
  constructor(
    public cls: MailErrorClass,
    public code?: number,
  ) {
    super(cls); // never the server's own words
  }
}

function classify(e: unknown, otherwise: MailErrorClass): SmtpError {
  if (e instanceof SmtpError) return e;
  const m = e instanceof Error ? e.message : String(e);
  if (/certificate|handshake|\btls\b|\bssl\b/i.test(m)) return new SmtpError("tls");
  if (/\bdns\b|resolve|ENOTFOUND|unknown host/i.test(m)) return new SmtpError("dns");
  return new SmtpError(otherwise);
}

interface Reply {
  code: number;
  lines: string[];
}

interface Limits {
  answerMs: number;
  deadline: number;
}

class Session {
  private buf = new Uint8Array(0);
  /** what a connection that fails right now means */
  phase: MailErrorClass = "refused";

  constructor(
    private conn: Conn,
    private limits: Limits,
  ) {}

  /** every wait has a limit: one answer, and the session as a whole */
  async wait<T>(p: Promise<T>, ms = this.limits.answerMs): Promise<T> {
    const left = Math.min(ms, this.limits.deadline - Date.now());
    let timer: ReturnType<typeof setTimeout> | undefined;
    p.catch(() => {}); // the loser of the race must not be an unhandled rejection
    try {
      return await Promise.race([
        p,
        new Promise<never>((_, no) => {
          timer = setTimeout(() => no(new SmtpError("timeout")), Math.max(left, 0));
        }),
      ]);
    } catch (e) {
      throw classify(e, this.phase);
    } finally {
      clearTimeout(timer);
    }
  }

  /** bytes that came before anybody asked for them */
  get pending(): number {
    return this.buf.length;
  }

  private async line(until: number): Promise<string> {
    for (;;) {
      const nl = this.buf.indexOf(10);
      if (nl > MAX_LINE_BYTES || (nl < 0 && this.buf.length > MAX_LINE_BYTES)) throw new SmtpError("protocol");
      if (nl >= 0) {
        const line = new TextDecoder().decode(this.buf.subarray(0, nl)).replace(/\r$/, "");
        this.buf = this.buf.slice(nl + 1);
        return line;
      }
      const more = await this.wait(this.conn.read(), until - Date.now());
      if (more === null) throw new SmtpError(this.phase);
      const next = new Uint8Array(this.buf.length + Math.min(more.length, MAX_LINE_BYTES * MAX_REPLY_LINES));
      next.set(this.buf);
      next.set(more.subarray(0, next.length - this.buf.length), this.buf.length);
      this.buf = next;
    }
  }

  /** One whole answer, several lines or not, within one answer's time. */
  async reply(): Promise<Reply> {
    const until = Date.now() + this.limits.answerMs;
    const lines: string[] = [];
    let code = 0;
    for (;;) {
      const m = /^([2-5]\d\d)([ -]|$)(.*)$/.exec(await this.line(until));
      if (!m || (code !== 0 && Number(m[1]) !== code)) throw new SmtpError("protocol");
      code = Number(m[1]);
      lines.push(m[3]!);
      if (m[2] !== "-") break;
      if (lines.length >= MAX_REPLY_LINES) throw new SmtpError("protocol");
    }
    if (code === 421) throw new SmtpError("protocol", 421); // the server is closing
    return { code, lines };
  }

  async send(data: string): Promise<void> {
    await this.wait(this.conn.write(enc.encode(data)));
  }

  async command(line: string): Promise<Reply> {
    await this.send(line + "\r\n");
    return this.reply();
  }

  /** Sends a command and needs one of `codes`; anything else ends the session with `cls`. */
  async expect(line: string | null, codes: number[], cls: MailErrorClass): Promise<Reply> {
    const r = line === null ? await this.reply() : await this.command(line);
    if (!codes.includes(r.code)) throw new SmtpError(cls, r.code);
    return r;
  }

  private async hello(name: string): Promise<string[][]> {
    const r = await this.expect(`EHLO ${name}`, [250], "protocol");
    return r.lines.slice(1).map((l) => l.trim().toUpperCase().split(/[ =]+/));
  }

  /** Greeting, TLS, sign-in. */
  async start(server: Server, tls: boolean): Promise<void> {
    await this.wait(this.conn.opened());
    this.phase = "protocol";
    await this.expect(null, [220], "protocol");
    const name = server.from_address.slice(server.from_address.indexOf("@") + 1);
    let caps = await this.hello(name);
    if (!tls) {
      if (!caps.some((c) => c[0] === "STARTTLS")) throw new SmtpError("no_starttls");
      await this.expect("STARTTLS", [220], "no_starttls");
      // anything already waiting was sent without encryption, by whoever sits in between
      if (this.pending > 0) throw new SmtpError("protocol");
      this.phase = "tls";
      await this.wait(this.conn.startTls());
      caps = await this.hello(name); // forget everything heard before
      this.phase = "protocol";
    }
    const auth = caps.filter((c) => c[0] === "AUTH").flatMap((c) => c.slice(1));
    if (auth.includes("LOGIN") && !auth.includes("PLAIN")) {
      await this.expect("AUTH LOGIN", [334], "login");
      await this.expect(b64(server.username), [334], "login");
      await this.expect(b64(server.password), [235], "login");
    } else {
      await this.expect("AUTH PLAIN " + b64(`\0${server.username}\0${server.password}`), [235], "login");
    }
  }

  /** One mail. A refusal of this mail comes back; what ends the session is thrown. */
  async mail(server: Server, to: string, message: string): Promise<{ error: MailErrorClass; code: number } | null> {
    const from = await this.command(`MAIL FROM:<${server.from_address}>`);
    if (from.code !== 250) throw new SmtpError(from.code === 530 ? "login" : "sender_refused", from.code);
    const rcpt = await this.command(`RCPT TO:<${to}>`);
    if (rcpt.code !== 250 && rcpt.code !== 251) return { error: "recipient_refused", code: rcpt.code };
    const data = await this.command("DATA");
    if (data.code !== 354) return { error: data.code >= 400 ? "recipient_refused" : "protocol", code: data.code };
    await this.send(dotStuff(message) + ".\r\n");
    const done = await this.reply();
    if (done.code !== 250) return { error: done.code >= 400 ? "recipient_refused" : "protocol", code: done.code };
    return null;
  }

  async reset(): Promise<void> {
    await this.expect("RSET", [250], "protocol");
  }

  async quit(): Promise<void> {
    try {
      await this.wait(this.conn.write(enc.encode("QUIT\r\n")), QUIT_MS);
      await this.wait(this.conn.read(), QUIT_MS);
    } catch {
      /* the mails are already answered */
    }
  }

  async close(): Promise<void> {
    try {
      await this.wait(this.conn.close(), QUIT_MS);
    } catch {
      /* nothing to do about a connection that will not close */
    }
  }
}

export interface Options {
  /** latest end of the session, besides SESSION_MS */
  until?: number;
  answerMs?: number;
  sessionMs?: number;
  /**
   * called once for each mail as soon as its fate is known, before the next one is sent. `beforeAny`: the connection
   * failed before the first mail began, which is the server's or the settings' fault and not the mail's
   */
  onResult?: (index: number, result: SendResult, beforeAny: boolean) => Promise<void>;
}
/** Either way of sending: at most MAX_PER_CONNECTION mails, one result each. */
export type Sender = (mails: Outgoing[], o?: Options) => Promise<Delivery>;

export interface Delivery {
  results: SendResult[];
  /** what ended the connection early, if something did */
  failure: { error: MailErrorClass; code?: number } | null;
}

/**
 * At most MAX_PER_CONNECTION mails over one connection. A failure of the connection, the TLS or the sign-in is the
 * result of every mail; one that happens later is the result of the mail under way, and the rest are `untried`.
 */
export async function deliver(transport: Transport, server: Server, mails: Outgoing[], o: Options = {}): Promise<Delivery> {
  if (mails.length > MAX_PER_CONNECTION) throw new Error("too many mails for one connection");
  const results: SendResult[] = [];
  const set = async (i: number, r: Omit<SendResult, "to">, beforeAny = false) => {
    results[i] = { to: mails[i]!.to, ...r };
    await o.onResult?.(i, results[i]!, beforeAny);
  };
  const failed = (e: SmtpError) => (e.code === undefined ? { error: e.cls } : { error: e.cls, code: e.code });

  // what cannot be written as a mail never reaches the server
  const ready: { i: number; to: string; message: string }[] = [];
  for (const [i, m] of mails.entries()) {
    try {
      ready.push({ i, to: m.to, message: buildMessage(server, m, Date.now()) });
    } catch (e) {
      if (!(e instanceof MailInputError)) throw e;
      await set(i, { ok: false, error: e.field === "to" ? "recipient_refused" : "protocol" });
    }
  }
  if (ready.length === 0) return { results, failure: null };

  clean(server.username, "username", 254);
  clean(server.password, "password", 256);
  if (!(PORTS as readonly number[]).includes(server.port)) throw new MailInputError("port");
  const tls = server.port === 465;
  const deadline = Math.min(o.until ?? Infinity, Date.now() + (o.sessionMs ?? SESSION_MS));
  let session: Session | null = null;
  let done = 0;
  let underWay = false;
  let failure: Delivery["failure"] = null;
  try {
    let conn: Conn;
    try {
      conn = transport(server.host, server.port, tls);
    } catch (e) {
      throw classify(e, "refused");
    }
    session = new Session(conn, { answerMs: o.answerMs ?? ANSWER_MS, deadline });
    await session.start(server, tls);
    for (const r of ready) {
      if (done > 0) {
        if (deadline - Date.now() < MIN_LEFT_MS) break;
        await session.reset();
      }
      underWay = true;
      const refused = await session.mail(server, r.to, r.message);
      underWay = false;
      done++;
      await set(r.i, refused ? { ok: false, ...refused } : { ok: true });
    }
    await session.quit();
  } catch (e) {
    if (!(e instanceof SmtpError)) throw e;
    failure = failed(e);
  } finally {
    await session?.close();
  }
  // whom the failure belongs to: everybody before the first mail began, otherwise the one under way
  const beforeAny = done === 0 && !underWay;
  for (const [n, r] of ready.entries()) {
    if (results[r.i]) continue;
    if (failure && (beforeAny || (underWay && n === done))) await set(r.i, { ok: false, ...failure }, beforeAny);
    else await set(r.i, { ok: false, ...(failure ?? { error: "timeout" as const }), untried: true });
  }
  return { results, failure };
}

/** What the administrator reads: what happened and what to do. Fixed texts only. */
export function mailErrorText(error: MailErrorClass, code: number | undefined, port: number): string {
  const c = code === undefined ? "" : ` (code ${code})`;
  const temporary = code !== undefined && code < 500;
  switch (error) {
    case "dns":
      return "No server was found under this name. Check the spelling of the server name.";
    case "refused":
      return `No connection to the server on port ${port}. Check the server name and the port (some providers only offer one of 465 and 587). The server also needs a valid public certificate for this name.`;
    case "timeout":
      return "The server did not answer in time. Check the server name and the port, or try again later.";
    case "tls":
      return "No secure connection could be made. The server needs a valid public certificate for exactly this name.";
    case "no_starttls":
      return "The server offers no encryption on port 587, so nothing was sent, not even the password. Try port 465, or ask your provider.";
    case "login":
      return temporary
        ? `The server cannot check the password right now${c}. Try again later.`
        : `The server refused the user name or password${c}. Some providers need a special app password, or SMTP sign-in switched on.`;
    case "sender_refused":
      return `The server refused the sender address${c}. Use an address that this user name may send from.`;
    case "limit":
      return "A limit of the mail account is reached. It is tried again.";
    case "recipient_refused":
      return temporary ? `The server did not take the mail right now${c}. It is tried again.` : `The server refused the mail for this address${c}. Check the address.`;
    default:
      return `The server answered in an unexpected way${c}. Check the server name and the port, and try again.`;
  }
}
