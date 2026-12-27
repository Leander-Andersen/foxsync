## 98. Mail (SMTP and the smtp2go API)

An administrator gives the server a mail account of any provider (SMTP), or an smtp2go API key; foxsync sends
invitations through it. "How to send" chooses. Website only
(`GET`/`PUT`/`DELETE /app/api/admin/mail`, `POST .../mail/test`): a computer's token must not be able to redirect mail,
and a password on a command line ends up in the shell history.

### Settings
- Sender name, sender address, the limits and "Who to ask" belong to both ways. The server, port, user name and password
  belong to SMTP, the region and API key to the API. Changing the way keeps the other's; removing removes both.
- A secret is asked for only when there is none that may be used: the password again when server, port or user name
  differ from those it was typed for, the key never for a change of region (it only goes to smtp2go).
- "Who to ask" (optional, one line, 200 characters) ends the invitation: "Questions? Ask …." Empty: no line.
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

### The smtp2go API (`worker/src/mailApi.ts`)
Both ways are one `Sender` (`smtp.ts`): a batch of mails in, one result each, reported before the next. Queue, limits,
pauses, retries, test mail, audit lines and the state display do not know which it is; only the words differ.

What it relies on (read 2026-12-27):
- `POST /v3/email/send`, JSON `sender`, `to`, `subject`, `text_body`, `custom_headers`, `fastaccept: false`; the key in
  `X-Smtp2go-Api-Key`. A 200 can still be a failure: `data.succeeded` and `data.failed` say
  (https://developers.smtp2go.com/reference/send-standard-email).
- Hosts `api.`, `us-api.`, `eu-api.`, `eu2-api.` (EEA-hosted servers only), `au-api.smtp2go.com`
  (https://developers.smtp2go.com/docs/endpoints). The form offers these five, EU first; no other host can be named.
- 401 no valid key, 403 and `ENDPOINT_PERMISSION_DENIED` (seen with 400) no permission, 429 too fast, 5xx theirs
  (https://developers.smtp2go.com/docs/response-codes). Errors are `data.error_code`, `data.error` and at times
  `field_validation_errors.fieldname`. The key needs only `/email/send`.
- A sender must be verified, domain or single address
  (https://developers.smtp2go.com/docs/getting-started#sender-verification). Keys can have their own rate limit ("API key
  ratelimit exceeded"); the free plan allows 200 a day and 1,000 a month
  (https://developers.smtp2go.com/docs/rate-limiting).

Not documented there: the text of a refused sender, of a reached plan limit and of `failures`. `judge` recognises them
by their words (without addresses); what it does not recognise fails that mail (in a 200) or counts as one try and holds
the queue (another status). One request per mail, `redirect: manual`, 15 seconds, at most 64 KiB of answer read; nothing
of the answer is stored or shown.

| Answer | Class | Queue |
|---|---|---|
| 401, 403, no permission | `login` | stops |
| sender not verified | `sender_refused` | stops |
| address refused, `succeeded 0` | `recipient_refused` | that mail fails, the others go on |
| 429, rate or plan limit | `limit` | held, no try lost |
| no connection, 5xx | `refused` | held, no try lost |
| redirect, 404 | `protocol` | held, no try lost |
| no answer in time, anything else | `timeout`, `protocol` | that mail loses a try (it may have been taken), held |

Tests use a made-up service. A local test server may send to one on `127.0.0.1` through the variable
`MAIL_API_TEST_URL`, which is read only together with the development sign-in.

### Queue (`worker/src/mailQueue.ts`, over `invites`)
`queued` -> `sending` (claimed by one `UPDATE ... RETURNING`, under a lease) -> `sent` or `failed`. Each server answer is
written down before the next mail starts.
- A refusal for the moment (4xx), or a connection that breaks while a mail is under way: again after 10 minutes,
  1 hour, 6 hours, then `failed`.
- 5xx for one address: `failed` at once. A refused sign-in or sender stops the whole queue until the settings are saved
  or a test works.
- A failure before the first mail of a connection (name, port, time-out, certificate, no STARTTLS, a greeting or
  sign-in refused for the moment) is the server's fault: the queue is **held**, 10 minutes, 30 minutes, then an hour
  at a time, one try each, and no mail loses a try. It goes on by itself; saving the settings, a test that arrives or
  "Try now" start at once.
- Limits per minute, hour and day (20, 200, 500) count every mail handed to the server, the test mail too, in a table
  of its own (`mail_sends`, times only, a day), so that replacing or repeating an invitation does not reset them.
- **Twice is possible** when the Worker stops or the connection breaks after the server took a mail and before that is
  written down. The row is tried again after 10 minutes, within the same number of tries.

### The page (`ui/src/views/admin/Mail.tsx`)
One form; a saved password is never shown, only replaced. Changing server, port or user name makes the field required
again, and a test mail can only be sent with what is saved. A stopped queue says why, with "Test and start again";
saving also starts it. A held queue says why and when the next try is. Removing is a hold button. "How to send" comes first and only the fields of the chosen way show.
`agent/scripts/e2e-mail.sh` runs it against the local Worker.

Provider help (checked 2026-12-26): Google needs an app password
(https://support.google.com/accounts/answer/185833, https://knowledge.workspace.google.com/admin/gmail/send-email-from-a-printer-scanner-or-app);
Microsoft 365 is smtp.office365.com on 587, and password sign-in is to be off by default at the end of January 2027
(https://techcommunity.microsoft.com/blog/exchange/updated-exchange-online-smtp-auth-basic-authentication-deprecation-timeline/4489835).
Relays that know the sender by address do not work: a Worker has no fixed one.

### Vendor documentation
- https://developers.cloudflare.com/workers/runtime-apis/tcp-sockets/ (connect, startTls, certificate checks, blocked
  addresses and port 25, no own certificate authority)
- https://developers.cloudflare.com/workers/platform/limits/
