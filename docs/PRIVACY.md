# Privacy: invitations and mail, server logs, diagnostics

What a foxsync server stores when an administrator invites people, what its logs keep and what diagnostics collects. It
does not yet cover everything a server stores (accounts, computers, the encrypted profiles). It describes the software; whoever runs a server decides the rest and answers for it. It is not legal
advice.

## Invitations: what is stored

| What | Why | Kept |
|---|---|---|
| The invited email address (and a second one, if the person may sign in with either) | to give that person, and nobody else, an account at the first sign-in | used: as long as the account; withdrawn or expired (after 30 days): 90 days more |
| The name from the invitation or the file | to name the account | as above |
| Who invited, when, and what became of the mail (sent, or why not) | so an administrator can see and repeat it | as above |
| The addresses on the Cloudflare login list | Cloudflare lets only these reach the website | until foxsync takes off what it added, or an administrator removes it |
| Which addresses foxsync put on the login list | so that it takes off its own entries and no others | as long as the entry is on the list; for a list that is not connected any more, 90 days at most: less when it is connected again, an administrator has the page forget it, or the account is deleted (the deletion then says once which entry to remove at Cloudflare by hand) |
| An address attached to an account that still has to go on the login list | to do it | until it is on the list |
| The Cloudflare token given on the Invitations page (encrypted), with the account and list it is for | to change the login list | until an administrator disconnects |
| An address waiting to be taken off the login list | to do it | until Cloudflare answers. If the login list is disconnected (or its three secrets removed), or Cloudflare refuses the removal, it stays until the list is connected again |
| When a mail was handed to the mail server (the time only) | to keep the limits of the mail account | one day |
| Lines in the audit log with the address | to see who was given access | as long as the audit log is kept |
| The mail server's name, user name, sender and password (encrypted), or an smtp2go API key (encrypted); the "Who to ask" text | to send the invitations | until an administrator removes them |

Deleting an account removes its invitations too.

## A file of people

A file chosen under "Invite from a file" is read in the administrator's browser and is not uploaded. Only the addresses
and names that are invited are sent to the server. To show what would happen, the preview sends the addresses and names
of the file's rows to the server first, which answers and stores nothing.

## Who else receives it

- **Cloudflare** holds the login list and checks each sign-in against it.
- **The mail server the operator chose** receives each invitation: the invited address (the one the mail goes to; a
  second one is not named), the inviting administrator's address, the address of the website and the date the
  invitation ends, and the "Who to ask" text if one is set. The mail contains nothing secret.
- **smtp2go**, if the operator chose its API (or its SMTP server): it receives the same, over its programming interface,
  and is then a processor of the invited addresses. It keeps its own record of the mails it sends. The operator chooses
  the region the mail is handed to (European Union unless changed); where smtp2go stores its records is set by the
  operator's account there, and any agreement on processing is between the operator and smtp2go.

foxsync is built to keep its data at rest in the EU (DESIGN section 1; the database and file storage are created with the EU jurisdiction).

## How your computers are doing

So that the website can tell you when foxsync on a computer does not work, each computer reports to your server what its
own check found: codes from a fixed list (for example "a program file is missing", "background sync is not running",
"the last update failed" with a reason code) and since when. No text, file names, paths, addresses or profile names. It is
sent only when something changed, at most every few minutes, and the server keeps the latest report only.
You and your administrator see it. This is part of running the service, so it does not depend on
your diagnostics choice.

## Server logs

A server with logging on (the `observability` block in `worker/wrangler.toml`; on in this repository) has Cloudflare
keep a record of requests, to find faults and slow spots. Cloudflare holds it; only who may sign in to the operator's
Cloudflare account, or has a token of it, can read it. It is kept for at most 7 days. It is **not** tied to the EU:
it follows the account's "Customer Metadata Boundary" setting, and without one Cloudflare may store it anywhere.

| Record | What is in it | What is left out |
|---|---|---|
| Per request (Cloudflare writes it) | time, method, web address and path, request headers, **the IP address** (in headers such as `cf-connecting-ip`), program and version (user agent), what Cloudflare knows about the connection (such as country, city and network), answer status, durations | what was sent and answered; query strings; the values of cookie and authorization headers and of headers whose name contains auth, jwt, key, secret or token |
| Trace of a request (Cloudflare writes it) | method and path, user agent, language and encoding headers, coarse location (country, region, city, time zone, network), the database statements without their values, names of stored files (hashes and release files), addresses the server itself called | query strings, database values, contents |
| Messages of the server itself | what a background job did (counts), and for a fault its kind and the first part of its error text, at times with a database id | requests and their contents |

Cloudflare also groups failures into "Issues" from these records.

An error text comes from the program or the database; foxsync does not put addresses or tokens into one on purpose.

The website sends no email address in a path: the administration's requests carry it in the body, which is not logged.
The redaction of headers is Cloudflare's own and works by the header's name.

## Diagnostics

Only for an account that said yes, and only if the server has the module ([section 101](design/101-diagnostics.md)).

| Collected | In plain words |
|---|---|
| time, count | when something last happened, and how often |
| foxsync version, system, system version, processor kind | what it runs on; numbers and fixed words only |
| browser | which browser (Firefox, Chrome, Brave and so on) |
| step, code, kind | what foxsync was doing, what went wrong, and for a conflict what kind of thing, each from a fixed list |
| duration, files, bytes, memory | how much and how long, rounded |
| id | a random number, so a report sent twice counts once |
| which computer and account | from the sign-in that sent it; the administrator sees their names |

An account is at Off, Errors or Detailed. The table above is what Errors collects. Detailed is the person's own choice,
ends by itself after 7 days, and adds for every step of a sync or update, also when it went well:

| Collected at Detailed | In plain words |
|---|---|
| step, result, code, layer, browser family | which step, how it ended, from fixed lists |
| run, order | a random number that ties the steps of one sync together |
| found, left out, uploaded, written | how many bookmarks, history entries, settings, add-ons and other files |
| why left out | how many were in use, unreadable, not synced by the rules or too large |
| durations, bytes, requests, parallel uploads | how long each part took and how much was moved, rounded |

The server also stores the level, its end date and whether an administrator asked for Detailed (until answered).

No file names, page addresses, bookmarks, passwords or error texts. Events and steps are deleted after 14 days; Cloudflare's
database recovery can bring deleted rows back for up to 30 days. Switching it off deletes the account's events and steps.
