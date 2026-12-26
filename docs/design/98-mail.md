## 98. Mail (SMTP)

An administrator gives the server a mail account of any provider; foxsync sends invitations through it. Website only
(`GET`/`PUT`/`DELETE /app/api/admin/mail`, `POST .../mail/test`): a computer's token must not be able to redirect mail,
and a password on a command line ends up in the shell history.

### Settings
- Port 465 (TLS from the start) or 587 (STARTTLS). Nothing is sent without encryption: a server that offers no STARTTLS,
  or whose offer was cut out on the way, gets neither password nor mail. Anything sent in the clear behind the answer to
  STARTTLS ends the connection.
- The server is a public DNS name: no IP address in any notation, no local names, not the server's own name. Cloudflare
  refuses private addresses, its own, and port 25 when connecting.
- The password needs `SETTINGS_KEY`, is stored sealed and bound to server, port and user name, and is in no answer,
  audit line or log. Changing one of the three needs it typed again.
- Errors are a class (`dns`, `refused`, `timeout`, `tls`, `no_starttls`, `login`, `sender_refused`,
  `recipient_refused`, `protocol`), the three-digit code and a fixed text. Never what the other side said, so the test
  button is no scanner. On Workers a bad certificate on 465 and an unknown name can show as `refused`; its text says so.
- The test mail goes to the signed-in administrator's own address, at most 5 in 10 minutes (counted in the audit log).

### Client (`worker/src/smtp.ts`, `smtpSocket.ts`)
`AUTH PLAIN`, else `AUTH LOGIN`. Up to 10 mails per connection. 15 seconds per answer, 60 per connection; a line over
1,000 bytes or an answer over 50 lines ends it. Plain text, UTF-8 in base64, RFC 2047 words for subject and name. One
function (`clean`) checks every value before a command or header is built from it.

### Queue (`worker/src/mailQueue.ts`, over `invites`)
`queued` -> `sending` (claimed by one `UPDATE ... RETURNING`, under a lease) -> `sent` or `failed`. Each server answer is
written down before the next mail starts.
- A refusal for the moment (4xx) or a broken connection: again after 10 minutes, 1 hour, 6 hours, then `failed`.
- 5xx for one address: `failed` at once. A refused sign-in or sender stops the whole queue until the settings are saved
  or a test works.
- Limits per minute, hour and day (20, 200, 500), counted over every try.
- **Twice is possible** when the Worker stops or the connection breaks after the server took a mail and before that is
  written down. The row is tried again after 10 minutes, within the same number of tries.

### Vendor documentation
- https://developers.cloudflare.com/workers/runtime-apis/tcp-sockets/ (connect, startTls, certificate checks, blocked
  addresses and port 25, no own certificate authority)
- https://developers.cloudflare.com/workers/platform/limits/
