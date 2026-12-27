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
- Repeating a call changes nothing. 100 people a call, 500 with `dry_run` (the preview: answers, stores nothing).
- **Never two people in one account.** Entries that share an address are one person only when they have the same
  addresses and no names that say otherwise, or all addresses of one are among the other's (for two rows: under the
  same name). Otherwise neither is invited (`conflict`), against the same call, open invitations and accounts. The file
  reader has the same rule for its rows, over every address a row has, whichever is used.
- A request that was refused: `denied`, unless the entry says `invite_refused`.
- One of two addresses got an account another way: only that one is dropped.
- Only an ordinary address is invited (a domain with a dot, no stray dots).

### Mail
The mail names only the address it goes to. Failed mails can be sent again together, except addresses the mail server
refused for good. Inviting again keeps the hour's pause after a mail that went out.

The queue of section 98. Invitations add the text, hold mail while the address is not yet on the login list, and keep
the site's address for the runs without a request: taken from the URL of the administrator's request (https only, no
forwarded header), stored with the invitations. Limits are those of section 98 (20 a minute, 200 an hour by default), so
300 mails take about one and a half hours with a page open and longer by the ten-minute job alone.

### Login list (`worker/src/accessList.ts`)
- Addresses attached to an existing account go on the list by themselves (`access_list_additions`), as invitations do.
- `PATCH .../gateway/lists/{id}` with `append` or `remove`, 50 addresses a call, removals first; `GET .../items` before
  every change, to know what is there and how many of the 1,000 places are free. The answer must be the whole list
  (`result_info.total_count` items), else nothing changes (`bad_answer`).
- What is about to be added is noted in `access_list_ours` **before** the call, so that a cut-off call is not taken for
  an entry made by hand. Whatever of it nobody needs any more (withdrawn, expired, detached, deleted) is queued in
  `access_list_removals`.
- A refused change is made again in halves down to the one address, which is marked by name; the others go on. A refused
  removal is listed on the page. "Try again" tries them once more.
- Cloudflare documents no rule for what an entry of an email list may look like (only 1,000 entries, no duplicates),
  hence the check of the address before and the search for the refused one after.
- Only entries foxsync added are taken off by itself, and never one that an account, an open invitation or an
  administrator needs. Detaching an address answers with what becomes of it.
- By hand, only entries foxsync knows nothing about can be removed (hold button).
- Every write of an administrator here and on the mail page looks again, in the same batch, that they still are one
  (`asAdmin`). What is written after a call to Cloudflare only records what happened there.
- Deleting an account (section 95) takes the person's address out of the invitations and off the list; it can be
  invited again at once, also while its removal still waits.
- A failure is stored as a kind (token refused, list not found, rate limited, unreachable, refused, full), never
  Cloudflare's text, and the list is left alone for 1 to 10 minutes.
- The token is used in one header; redirects are not followed, every call has a time limit. `CF_API_BASE` replaces
  Cloudflare only where the local development bypass is on.

### Which list, and which token (`worker/src/listConnection.ts`, `listApi.ts`)
- The three Worker secrets when all are set; else what an administrator connected on the page. Website only: a
  computer's token cannot say who reaches the sign-in page. `foxsync admin invites` shows the state.
- The page's token is stored sealed (`secretbox.ts`, purpose `cflist`, bound to account and list), in no answer, audit
  line, log or error. A new account or list needs the token typed again. `discover` stores nothing.
- What foxsync noted as its own (`access_list_ours`, the removals, the flags on invitations) speaks of **one** list
  (`access_list_link.notes_list`), whether the page or the secrets name it. When another list comes (also by changed
  secrets), in one batch under the list job's lease: the notes go to `access_list_parked` under the old list, so an
  entry somebody made by hand on the new one is never taken for ours; open invitations are put on the new list; what
  was parked for the new list earlier comes back. The page shows each old list with its addresses until it is connected
  again or an administrator forgets it (hold). Disconnecting keeps the notes and leaves the list as it is.
- Parked addresses do not outlive the person: deleting the account removes them, and the answer to that request names
  them once, to be removed at Cloudflare by hand. A removal of a deleted account that still waits is never parked
  (`of_deleted`); a change of list names it once instead. Parked notes go by themselves after 90 days.
- The end date comes from the token check (`/user/tokens/verify`, else the account's), when Cloudflare says it.
- `GET /accounts` has no documented permission: when the token sees no account, the administrator types the id.
- Migration 0029 only adds tables; an older Worker ignores them and uses the secrets.

### The file (`ui/src/csv.ts`)
Read in the browser only. UTF-8, UTF-16 and Windows-1252; comma, semicolon, tab, `sep=`; RFC 4180 quotes; the
`version:` row of Microsoft's templates; at most 5 MB and 10,000 rows. When the address column is not certain, the page
asks. A guest's `#EXT#` login name is never used as an address.

### Vendor documentation
- https://developers.cloudflare.com/api/resources/zero_trust/subresources/gateway/subresources/lists/methods/list/,
  .../create/, .../get/ (Zero Trust Write)
- https://developers.cloudflare.com/api/resources/user/subresources/tokens/methods/verify/ (`expires_on`),
  https://developers.cloudflare.com/api/accounts/methods/list/
- https://developers.cloudflare.com/fundamentals/api/how-to/account-owned-token-template/ (the link that fills in the
  permission; `teams` is Zero Trust)
- https://developers.cloudflare.com/api/resources/zero_trust/subresources/gateway/subresources/lists/ (edit, items,
  permission "Zero Trust Write"),
  .../lists/subresources/items/methods/list/ (`result_info.total_count`)
- https://developers.cloudflare.com/cloudflare-one/reusable-components/lists/ (1,000 entries, no duplicates)
- https://developers.cloudflare.com/cloudflare-one/access-controls/policies/ (one matching Allow policy is enough)
- https://developers.cloudflare.com/d1/platform/limits/
