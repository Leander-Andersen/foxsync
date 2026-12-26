## 100. Invitations

An administrator invites addresses, one, several (`foxsync admin invite`) or from a CSV file. Each invited person gets
an account at the first sign-in, without a second approval. Cloudflare Access still decides who reaches the site; the
Worker adds the addresses to a Zero Trust list the Access policy names. Mail and list are each optional.

### What an invitation gives (`worker/src/invites.ts`)
- One account, to the verified address (or the second one named with it), once, before 30 days are over. Made by
  `GET /app/api/session` in one guarded batch, so two sign-ins at once make one account.
- Never administrator rights. An invitation whose two addresses include an administrator's is refused, and an
  administrator's address is never attached next to another one.
- Withdrawn, expired and used invitations do nothing. An address that got an account another way uses the invitation up.
- A waiting sign-up request is approved by inviting, through `approveSignup`.
- Nothing in the mail is secret: signing in as the invited address is the proof.
- Repeating a call changes nothing. 100 people a call, 500 a status check.

### Mail
The queue of section 98. Invitations add the text, hold mail while the address is not yet on the login list, and keep
the site's address for the runs without a request: taken from the URL of the administrator's request (https only, no
forwarded header), stored with the invitations. Limits are those of section 98 (20 a minute, 200 an hour by default), so
300 mails take about one and a half hours with a page open and longer by the ten-minute job alone.

### Login list (`worker/src/accessList.ts`)
- `PATCH .../gateway/lists/{id}` with `append` or `remove`, 50 addresses a call, removals first; `GET .../items` before
  every change, to know what is there and how many of the 1,000 places are free.
- Only entries foxsync added are taken off by itself (withdrawn, expired, deleted account: `access_list_removals`), and
  never one that an account, an open invitation or an administrator needs.
- An invitation may be left with one of its two addresses (account deletion). An address whose invitation lost it while
  it was being added is queued to be taken off again.
- By hand, only entries foxsync knows nothing about can be removed (hold button).
- A failure is stored as a kind (token refused, list not found, rate limited, unreachable, refused, full), never
  Cloudflare's text, and the list is left alone for 1 to 10 minutes.
- The token is a Worker secret used in one header; redirects are not followed. `CF_API_BASE` replaces Cloudflare only
  where the local development bypass is on.

### The file (`ui/src/csv.ts`)
Read in the browser only. UTF-8, UTF-16 and Windows-1252; comma, semicolon, tab, `sep=`; RFC 4180 quotes; the
`version:` row of Microsoft's templates; at most 5 MB and 10,000 rows. When the address column is not certain, the page
asks. A guest's `#EXT#` login name is never used as an address.

### Vendor documentation
- https://developers.cloudflare.com/api/resources/zero_trust/subresources/gateway/subresources/lists/ (edit, items,
  permission "Zero Trust Write")
- https://developers.cloudflare.com/cloudflare-one/reusable-components/lists/ (1,000 entries, no duplicates)
- https://developers.cloudflare.com/cloudflare-one/access-controls/policies/ (one matching Allow policy is enough)
- https://developers.cloudflare.com/d1/platform/limits/
