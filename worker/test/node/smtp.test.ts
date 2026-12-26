// The SMTP client against a made-up server, and what a mail looks like. Nothing leaves this process.
import { describe, expect, it } from "vitest";
import { MailInputError, address, buildMessage, clean, deliver, dotStuff, mailErrorText, validHost, type Outgoing, type Server } from "../../src/smtp";
import { FakeSmtp, type FakeOptions } from "../lib/fakesmtp";

const server: Server = { host: "smtp.example.org", port: 465, username: "alice@example.org", password: "made-up password", from_name: "foxsync", from_address: "foxsync@example.org" };
const mail = (to = "bob@example.org", text = "Hello\n"): Outgoing => ({ to, subject: "Hi", text });
const fast = { answerMs: 200, sessionMs: 10_000 };

async function send(o: FakeOptions = {}, port = 465, mails = [mail()]) {
  const f = new FakeSmtp(o);
  const d = await deliver(f.transport, { ...server, port }, mails, fast);
  return { f, ...d };
}
/** the body of a received message, decoded */
const body = (data: string) => new TextDecoder().decode(Uint8Array.from(atob(data.split("\r\n\r\n")[1]!.replace(/\r\n/g, "")), (c) => c.charCodeAt(0)));

describe("a delivery", () => {
  it("465: encrypted from the start, AUTH PLAIN, one mail", async () => {
    const { f, results } = await send();
    expect(results).toEqual([{ to: "bob@example.org", ok: true }]);
    expect(f.commands.map((c) => c.split(" ")[0])).toEqual(["EHLO", "AUTH", "MAIL", "RCPT", "DATA", "QUIT"]);
    expect(f.lines.every((l) => l.tls)).toBe(true);
    expect(f.mails[0]).toMatchObject({ from: "foxsync@example.org", to: "bob@example.org" });
    expect(body(f.mails[0]!.data)).toBe("Hello\r\n");
    expect(f.closed).toBe(1);
  });

  it("587: STARTTLS first, a new EHLO, the password only afterwards", async () => {
    const { f, results } = await send({}, 587);
    expect(results[0]!.ok).toBe(true);
    expect(f.lines.filter((l) => !l.tls).map((l) => l.line)).toEqual(["EHLO example.org", "STARTTLS"]);
    expect(f.lines.filter((l) => l.tls)[0]!.line).toBe("EHLO example.org");
  });

  it.each([
    ["no STARTTLS offered (or cut out on the way), although AUTH is", { offerStartTls: false }, "no_starttls", undefined],
    ["STARTTLS refused", { answer: (v: string) => (v === "STARTTLS" ? "454 not now" : null) }, "no_starttls", 454],
    ["something sent in the clear behind the answer", { inject: "250 injected" }, "protocol", undefined],
    ["the handshake fails", { tlsError: "TLS Handshake Failed: certificate" }, "tls", undefined],
    ["no answer after the handshake", { answer: (v: string, _l: string, s: FakeSmtp) => (v === "EHLO" && s.tls ? "" : null) }, "timeout", undefined],
  ])("587 stops before the password: %s", async (_n, o, error, code) => {
    const { f, results } = await send(o as FakeOptions, 587);
    expect(results[0]).toMatchObject({ ok: false, error });
    expect(results[0]!.code).toBe(code);
    expect(f.commands.some((c) => c.startsWith("AUTH"))).toBe(false);
    expect(f.mails).toEqual([]);
    expect(f.closed).toBe(1);
  });

  it("AUTH LOGIN when that is all there is", async () => {
    const { f, results } = await send({ auth: "LOGIN" });
    expect(results[0]!.ok).toBe(true);
    expect(f.commands).toContain("AUTH LOGIN");
    const refused = await send({ auth: "LOGIN", password: "another" });
    expect(refused.results[0]).toEqual({ to: "bob@example.org", ok: false, error: "login", code: 535 });
  });

  it("a refused sign-in is the result of every mail, and the server's words are not passed on", async () => {
    const { results, failure, f } = await send({ password: "another" }, 465, [mail(), mail("carol@example.org")]);
    expect(failure).toEqual({ error: "login", code: 535 });
    expect(results).toEqual([
      { to: "bob@example.org", ok: false, error: "login", code: 535 },
      { to: "carol@example.org", ok: false, error: "login", code: 535 },
    ]);
    expect(f.commands.some((c) => c.startsWith("MAIL"))).toBe(false);
    expect(JSON.stringify(results)).not.toContain("credentials");
  });

  it("works when answers come byte by byte, slowly, and in several lines", async () => {
    expect((await send({ pieces: 1 }, 587)).results[0]!.ok).toBe(true);
    expect((await send({ delayMs: 20 })).results[0]!.ok).toBe(true);
    expect((await send({ answer: (v) => (v === "greeting" ? "220-one\r\n220-two\r\n220 three" : v === "." ? "250-a\r\n250 b" : null) })).results[0]!.ok).toBe(true);
  });

  it("several mails go over one connection with RSET between them; a refused one does not stop the others", async () => {
    const { f, results, failure } = await send(
      { answer: (v, l) => (v === "RCPT" && l.includes("gone@") ? "550 no such user" : v === "RCPT" && l.includes("busy@") ? "451 later" : null) },
      465,
      [mail(), mail("gone@example.org"), mail("busy@example.org"), mail("carol@example.org")],
    );
    expect(failure).toBeNull();
    expect(results.map((r) => [r.ok, r.error, r.code])).toEqual([
      [true, undefined, undefined],
      [false, "recipient_refused", 550],
      [false, "recipient_refused", 451],
      [true, undefined, undefined],
    ]);
    expect(f.mails.map((m) => m.to)).toEqual(["bob@example.org", "carol@example.org"]);
    expect(f.commands.filter((c) => c === "RSET")).toHaveLength(3);
    expect(f.connections).toBe(1);
  });

  it("closed in the middle: the mail under way failed, the rest were never tried", async () => {
    let n = 0;
    const { results, failure } = await send({ answer: (v) => (v === "." && ++n === 2 ? "421 bye" : null) }, 465, [
      mail(),
      mail("carol@example.org"),
      mail("dan@example.org"),
    ]);
    expect(failure).toEqual({ error: "protocol", code: 421 });
    expect(results[0]).toMatchObject({ ok: true });
    expect(results[1]).toEqual({ to: "carol@example.org", ok: false, error: "protocol", code: 421 });
    expect(results[2]).toEqual({ to: "dan@example.org", ok: false, error: "protocol", code: 421, untried: true });
  });

  it("each result is reported before the next mail is begun", async () => {
    const f = new FakeSmtp();
    const seen: number[] = [];
    await deliver(f.transport, server, [mail(), mail("carol@example.org")], {
      ...fast,
      onResult: async () => void seen.push(f.commands.filter((c) => c.startsWith("MAIL")).length),
    });
    expect(seen).toEqual([1, 2]);
  });

  it.each(["greeting", "EHLO", "AUTH", "MAIL", "RCPT", "DATA", "."])("closed instead of answering %s", async (at) => {
    const { results, f } = await send({ closeAt: at });
    expect(results[0]).toMatchObject({ ok: false, error: "protocol" });
    expect(f.closed).toBe(1);
  });

  it.each(["greeting", "EHLO", "AUTH", "MAIL", "RCPT", "DATA", "."])("no answer to %s: given up after the limit", async (at) => {
    const t = Date.now();
    const { results } = await send({ answer: (v) => (v === at ? "" : null) });
    expect(results[0]).toMatchObject({ ok: false, error: "timeout" });
    expect(Date.now() - t).toBeLessThan(1500);
  });

  it("a connection that never opens, is refused, has no name or a bad certificate", async () => {
    expect((await send({ openHangs: true })).results[0]).toMatchObject({ error: "timeout" });
    expect((await send({ openError: "proxy request failed, cannot connect to the specified address" })).results[0]).toMatchObject({ error: "refused" });
    expect((await send({ openError: "DNS lookup failed" })).results[0]).toMatchObject({ error: "dns" });
    expect((await send({ openError: "TLS certificate is not trusted" })).results[0]).toMatchObject({ error: "tls" });
  });

  it("the session as a whole has a limit too", async () => {
    const f = new FakeSmtp({ delayMs: 60 });
    const d = await deliver(f.transport, server, [mail()], { answerMs: 200, sessionMs: 150 });
    expect(d.results[0]).toMatchObject({ ok: false, error: "timeout" });
  });

  it.each([
    ["a line without end", "220 " + "x".repeat(5000)],
    ["more than 50 lines", "220-x\r\n".repeat(60) + "220 x"],
    ["a megabyte at once", "220-x\r\n".repeat(200_000)],
    ["no code", "hello there"],
    ["codes that change within one answer", "220-a\r\n250 b"],
  ])("ends the connection at %s", async (_n, greeting) => {
    const { results } = await send({ answer: (v) => (v === "greeting" ? greeting : null) });
    expect(results[0]).toMatchObject({ ok: false, error: "protocol" });
  });

  it("refused sender, and 530 as a missing sign-in", async () => {
    expect((await send({ answer: (v) => (v === "MAIL" ? "553 not yours" : null) })).results[0]).toMatchObject({ error: "sender_refused", code: 553 });
    expect((await send({ answer: (v) => (v === "MAIL" ? "530 sign in" : null) })).results[0]).toMatchObject({ error: "login", code: 530 });
    expect((await send({ answer: (v) => (v === "DATA" ? "554 no" : null) })).results[0]).toMatchObject({ error: "recipient_refused", code: 554 });
  });
});

describe("nothing can be smuggled into a command or a header", () => {
  const bad = ["a\r\nb", "a\nb", "a\rb", "a\0b", "a\tb", "a\u007fb", "a\u0085b", "a\u2028b", "a\ud800b"];
  it.each(bad)("clean refuses %j", (v) => {
    expect(() => clean(v, "x", 100)).toThrow(MailInputError);
  });

  it.each([
    "bob@example.org\r\nRCPT TO:<eve@example.org>",
    "bob@example.org, eve@example.org",
    "bob@example.org;eve@example.org",
    "bob@example.org eve@example.org",
    "<bob@example.org>",
    "bob@example.org> NOTIFY=SUCCESS",
    '"bob"@example.org',
    "Bob <bob@example.org>",
    "bøb@example.org",
    "bob@exämple.org",
    "bob@@example.org",
    "bob@localhost",
    "@example.org",
    "a".repeat(250) + "@example.org",
  ])("address refuses %j", (v) => {
    expect(() => address(v, "to")).toThrow(MailInputError);
  });

  it("a bad recipient or subject never reaches the server; the other mails do", async () => {
    const { f, results } = await send({}, 465, [mail("bob@example.org\r\nDATA"), { ...mail("carol@example.org"), subject: "x\r\nBcc: eve@example.org" }, mail()]);
    expect(results.map((r) => [r.ok, r.error])).toEqual([
      [false, "recipient_refused"],
      [false, "protocol"],
      [true, undefined],
    ]);
    expect(f.commands.join("\n")).not.toContain("eve@");
    expect(f.mails).toHaveLength(1);
  });

  it("nothing is connected when no mail can be written", async () => {
    const { f, results } = await send({}, 465, [mail("nobody")]);
    expect(results[0]!.ok).toBe(false);
    expect(f.connections).toBe(0);
  });

  it("refuses control characters in the server's values", async () => {
    const f = new FakeSmtp();
    for (const s of [{ username: "a\r\nb" }, { password: "a\0b" }, { from_address: "a@example.org>\r\n" }, { from_name: "x\r\ny" }])
      await deliver(f.transport, { ...server, ...s }, [mail()], fast).then(
        (d) => expect(d.results[0]!.ok).toBe(false),
        (e) => expect(e).toBeInstanceOf(MailInputError),
      );
    expect(f.connections).toBe(0);
  });
});

/** headers, unfolded */
const headers = (m: string) => Object.fromEntries(m.split("\r\n\r\n")[0]!.replace(/\r\n /g, " ").split("\r\n").map((l) => [l.slice(0, l.indexOf(":")), l.slice(l.indexOf(":") + 2)]));
const words = (v: string) =>
  v.replace(/(=\?UTF-8\?B\?[^?]*\?=) (?==\?)/g, "$1").replace(/=\?UTF-8\?B\?([^?]*)\?=/g, (_m, b) => new TextDecoder().decode(Uint8Array.from(atob(b), (c) => c.charCodeAt(0))));

describe("the message", () => {
  const from = { from_name: "foxsync på Åsgård", from_address: "foxsync@example.org" };
  const subject = "Du er invitert til å synkronisere nettleseren din, blåbærsyltetøy og rømmegrøt 🦊🦊🦊";
  const text = "Hei Ærlige Øystein!\n.\n..to prikker\r\n" + "lang ".repeat(400) + "\n";
  const m = buildMessage(from, { to: "bob@example.org", subject, text }, Date.UTC(2026, 11, 6, 9, 5, 3), "abc");

  it("has Date, Message-ID and MIME headers, and æøå comes through", () => {
    const h = headers(m);
    expect(h.Date).toBe("Sun, 06 Dec 2026 09:05:03 +0000");
    expect(h["Message-ID"]).toBe("<abc@example.org>");
    expect(h.To).toBe("<bob@example.org>");
    expect(words(h.Subject!)).toBe(subject);
    expect(words(h.From!)).toBe("foxsync på Åsgård <foxsync@example.org>");
    expect(h["Content-Type"]).toBe("text/plain; charset=utf-8");
    expect(body(m)).toBe(text.replace(/\r\n|\n/g, "\r\n"));
  });

  it("is ASCII with short lines ending in CRLF", () => {
    expect(/^[\x20-\x7e\r\n]*$/.test(m)).toBe(true);
    for (const l of m.split("\r\n")) expect(l.length).toBeLessThan(78);
    expect(m.replace(/\r\n/g, "")).not.toMatch(/[\r\n]/);
    expect(m.endsWith("\r\n")).toBe(true);
  });

  it("encodes what would be read as something else", () => {
    const h = headers(buildMessage({ from_name: 'Eve" <eve@example.org>, x', from_address: "a@example.org" }, { to: "bob@example.org", subject: "=?UTF-8?B?eA==?=", text: "" }, 0, "i"));
    expect(h.From).not.toContain("eve@");
    expect(words(h.From!)).toBe('Eve" <eve@example.org>, x <a@example.org>');
    expect(words(h.Subject!)).toBe("=?UTF-8?B?eA==?=");
  });

  it("new ids differ, and too long a text or subject is refused", () => {
    const one = () => headers(buildMessage(from, mail(), 0))["Message-ID"];
    expect(one()).not.toBe(one());
    expect(() => buildMessage(from, { ...mail(), subject: "x".repeat(201) }, 0)).toThrow(MailInputError);
    expect(() => buildMessage(from, { ...mail(), text: "x".repeat(20_001) }, 0)).toThrow(MailInputError);
  });

  it("dot-stuffing", () => {
    expect(dotStuff(".a\r\n.\r\n..b\r\nc.d\r\n")).toBe("..a\r\n..\r\n...b\r\nc.d\r\n");
  });
});

describe("the server name", () => {
  it.each(["smtp.example.org", "SMTP.Example.ORG.", "mail.sub-domain.example.co", "smtp.xn--sklod-vua.no", "smtp.example.xn--p1ai"])("takes %s", (h) => {
    expect(validHost(h, "sync.example.org")).toBe(h.toLowerCase().replace(/\.$/, ""));
  });
  it.each([
    "127.0.0.1", "10.0.0.5", "192.168.1.1", "169.254.169.254", "8.8.8.8", "2130706433", "0x7f000001", "0x7f.0.0.1", "0177.0.0.1", "127.1",
    "::1", "[::1]", "fe80::1", "::ffff:10.0.0.1", "localhost", "smtp", "a.localhost", "printer.local", "db.internal", "nas.lan", "x.home.arpa",
    "1.0.0.127.in-addr.arpa", "router.home", "sync.example.org", "Sync.Example.Org.", "smtp.example.org:25", "user@smtp.example.org",
    "smtp.example.org/x", "http://smtp.example.org", "smtp .example.org", "smtp.example.org\r\nx", "smtp..example.org", "-a.example.org",
    "smtp.éxample.org", "", "a".repeat(64) + ".example.org",
  ])("refuses %j", (h) => {
    expect(validHost(h, "sync.example.org")).toBeNull();
  });
});

it("every error class has a text that says what to do", () => {
  for (const e of ["dns", "refused", "timeout", "tls", "no_starttls", "login", "sender_refused", "recipient_refused", "protocol"] as const)
    expect(mailErrorText(e, undefined, 587).length).toBeGreaterThan(30);
  expect(mailErrorText("login", 535, 465)).toContain("refused the user name or password");
  expect(mailErrorText("login", 454, 465)).toContain("Try again later");
});
