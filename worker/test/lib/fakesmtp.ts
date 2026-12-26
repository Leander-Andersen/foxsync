// A made-up SMTP server, spoken to through smtp.ts's Conn: no sockets, no mail leaves. Used by the node and worker tests.
import type { Conn, Transport } from "../../src/smtp";

export interface FakeOptions {
  user?: string;
  password?: string;
  /** what EHLO offers for AUTH */
  auth?: string;
  offerStartTls?: boolean;
  /** replaces the answer to a command; return null to keep the normal one. "" answers nothing. */
  answer?: (verb: string, line: string, server: FakeSmtp) => string | null;
  /** every answer arrives in pieces of this many bytes */
  pieces?: number;
  delayMs?: number;
  /** the connection closes instead of answering this verb ("greeting", "EHLO", ..., "." for the end of DATA) */
  closeAt?: string;
  openError?: string;
  openHangs?: boolean;
  tlsError?: string;
  /** bytes sent in the clear right behind the answer to STARTTLS */
  inject?: string;
}

export interface Received {
  from: string;
  to: string;
  data: string;
}

export class FakeSmtp {
  /** every line the client sent, with whether it went encrypted */
  lines: { line: string; tls: boolean }[] = [];
  mails: Received[] = [];
  connections = 0;
  closed = 0;
  tls = false;
  private queue: (Uint8Array | null)[] = [];
  private wake: (() => void) | null = null;
  private input = "";
  private data: string | null = null;
  private mail = { from: "", to: "" };
  private login = 0;

  constructor(public o: FakeOptions = {}) {}

  transport: Transport = (_host, _port, tls) => {
    this.connections++;
    this.tls = tls;
    this.queue = [];
    this.input = "";
    this.data = null;
    this.login = 0;
    const greet = () => this.say("greeting", "220 fake.example.org ESMTP");
    const conn: Conn = {
      opened: async () => {
        if (this.o.openHangs) await new Promise(() => {});
        if (this.o.openError) throw new Error(this.o.openError);
        greet();
      },
      read: async () => {
        while (this.queue.length === 0) await new Promise<void>((r) => (this.wake = r));
        if (this.o.delayMs) await new Promise((r) => setTimeout(r, this.o.delayMs));
        const next = this.queue[0]!;
        if (next !== null) this.queue.shift();
        return next;
      },
      write: async (bytes) => this.receive(new TextDecoder().decode(bytes)),
      startTls: async () => {
        if (this.o.tlsError) throw new Error(this.o.tlsError);
        this.tls = true;
      },
      close: async () => void this.closed++,
    };
    return conn;
  };

  /** the lines the client sent, without the message bodies */
  get commands(): string[] {
    return this.lines.map((l) => l.line);
  }

  private push(x: Uint8Array | null): void {
    this.queue.push(x);
    this.wake?.();
  }

  say(verb: string, normal: string, line = ""): void {
    if (this.o.closeAt === verb) return this.push(null);
    const text = this.o.answer?.(verb, line, this) ?? normal;
    if (text === "") return;
    const bytes = new TextEncoder().encode(text.endsWith("\n") ? text : text + "\r\n");
    const size = this.o.pieces ?? bytes.length;
    for (let i = 0; i < bytes.length; i += size) this.push(bytes.slice(i, i + size));
  }

  private receive(chunk: string): void {
    this.input += chunk;
    for (;;) {
      const end = this.input.indexOf("\r\n");
      if (end < 0) return;
      const line = this.input.slice(0, end);
      this.input = this.input.slice(end + 2);
      if (this.data !== null) {
        if (line === ".") {
          const received = { ...this.mail, data: this.data };
          this.data = null;
          if (this.o.closeAt !== ".") this.mails.push(received);
          this.say(".", "250 2.0.0 queued", line);
        } else this.data += (line.startsWith(".") ? line.slice(1) : line) + "\r\n";
      } else this.command(line);
    }
  }

  private command(line: string): void {
    this.lines.push({ line, tls: this.tls });
    const user = this.o.user ?? "alice@example.org";
    const password = this.o.password ?? "made-up password";
    if (this.login === 1) {
      this.login = atob(line) === user ? 2 : 3;
      return this.say("AUTH-user", "334 UGFzc3dvcmQ6", line);
    }
    if (this.login > 1) {
      const ok = this.login === 2 && new TextDecoder().decode(Uint8Array.from(atob(line), (c) => c.charCodeAt(0))) === password;
      this.login = 0;
      return this.say("AUTH-password", ok ? "235 ok" : "535 5.7.8 wrong", line);
    }
    const verb = line.split(/[ :]/)[0]!.toUpperCase();
    switch (verb) {
      case "EHLO": {
        const offers = ["fake.example.org", "SIZE 1000000", ...(this.tls ? [`AUTH ${this.o.auth ?? "PLAIN LOGIN"}`] : (this.o.offerStartTls ?? true) ? ["STARTTLS"] : ["AUTH PLAIN"])];
        return this.say(verb, offers.map((x, i) => `250${i === offers.length - 1 ? " " : "-"}${x}`).join("\r\n"), line);
      }
      case "STARTTLS":
        return this.say(verb, "220 go ahead" + (this.o.inject ? "\r\n" + this.o.inject : ""), line);
      case "AUTH": {
        const [, method, arg] = line.split(" ");
        if (method === "LOGIN") {
          this.login = 1;
          return this.say(verb, "334 VXNlcm5hbWU6", line);
        }
        const given = new TextDecoder().decode(Uint8Array.from(atob(arg ?? ""), (c) => c.charCodeAt(0)));
        return this.say(verb, given === `\0${user}\0${password}` ? "235 2.7.0 ok" : "535 5.7.8 Bad credentials for " + user, line);
      }
      case "MAIL":
        this.mail = { from: line.replace(/^MAIL FROM:<(.*)>$/, "$1"), to: "" };
        return this.say(verb, "250 ok", line);
      case "RCPT":
        this.mail.to = line.replace(/^RCPT TO:<(.*)>$/, "$1");
        return this.say(verb, "250 ok", line);
      case "DATA": {
        const answer = this.o.answer?.(verb, line, this) ?? "354 end with .";
        if (answer.startsWith("354")) this.data = "";
        return this.say(verb, "354 end with .", line);
      }
      case "RSET":
        return this.say(verb, "250 ok", line);
      case "QUIT":
        return this.say(verb, "221 bye", line);
      default:
        return this.say(verb, "502 what?", line);
    }
  }
}
