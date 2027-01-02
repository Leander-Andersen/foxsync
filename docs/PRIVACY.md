# Privacy: what a foxsync server stores

The table and the notice the server itself shows are at `/privacy` on the server (design section 113). It describes the
software; whoever runs a server decides the rest and answers for it. It is not legal advice.

The server cannot read what you sync: it is encrypted on your computers with keys the server never sees unlocked.

## Everything that is stored

<!-- table -->
| What | What for | Legal basis | Where | How long | Who can see it | Unreadable to the server | Deleted by |
|---|---|---|---|---|---|---|---|
| Your email address, the name of your account, when you first and last signed in, and the number your sign-in service gives you | To know who may use the account | Needed to give you the service (GDPR art. 6(1)(b)) | Database (Cloudflare D1, EU) | As long as the account, earlier addresses of it included | You and the administrators | No | Deleting the account (yourself where the server allows it, or an administrator) |
| A request for an account: your email address, when, and who decided | So an administrator can let you in | Needed to give you the service (GDPR art. 6(1)(b)) | Database (Cloudflare D1, EU) | Approved: as long as the account. Refused or not answered: 90 days | The administrators | No | The nightly clean-up, or deleting the account |
| An invitation: the invited email address (and a second one, if given), name, who invited, what became of the mail | To give that person, and nobody else, an account | Legitimate interest: keeping the service safe and working (art. 6(1)(f)) | Database (Cloudflare D1, EU) | Used: as long as the account. Withdrawn or expired (after 30 days): 90 days more, longer while the address is still on the login list | The administrators | No | The background job, or deleting the account |
| Addresses put on, or to be put on or taken off, the Cloudflare login list | Only listed addresses reach the website | Legitimate interest: keeping the service safe and working (art. 6(1)(f)) | Database (Cloudflare D1, EU) and Cloudflare Access | Until the entry is taken off the list | The administrators | No | Taking the entry off, or deleting the account |
| Each computer you connect: its name, public key, operating system, foxsync version, when it was last seen and last synced | To sync with your computers and to show them to you | Needed to give you the service (GDPR art. 6(1)(b)) | Database (Cloudflare D1, EU) | While connected, and 90 days after removal (a blocked computer: as long as it is blocked) | You and the administrators | No | The nightly clean-up, or deleting the account |
| Connecting a computer: its name, a short code, the country the request came from and a keyed fingerprint of the IP address (not the address itself) | So you can tell the request is yours, and to stop guessing of codes | Legitimate interest: keeping the service safe and working (art. 6(1)(f)) | Database (Cloudflare D1, EU) | Deleted a day after the code runs out | You (country, name); nobody sees the fingerprint | No | The nightly clean-up, or deleting the account |
| Login tokens of your computers (only their fingerprints) | So a computer does not have to sign in each time | Needed to give you the service (GDPR art. 6(1)(b)) | Database (Cloudflare D1, EU) | Until they run out or the computer is removed | Nobody | Yes | Removing the computer, the nightly clean-up, deleting the account |
| What you sync: bookmarks, history (with marks of deleted visits, so that they are not passed on), browser settings (with zoom levels and what you allowed or blocked per site), add-ons (in Chrome-family browsers their store ids and names) and their settings and data, as the sync rules allow | This is the service | Needed to give you the service (GDPR art. 6(1)(b)) | File storage (Cloudflare R2, EU) | As long as the backup rules keep a version; a deleted profile 30 days more | Only your own computers (with your keys). The server and the administrators cannot read it | Yes | The backup rules, removing a deleted profile, starting over, deleting the account |
| About what you sync: profile names, browser family, when each version was made, by which computer and how large it is | To list your profiles and versions and to restore one | Needed to give you the service (GDPR art. 6(1)(b)) | Database (Cloudflare D1, EU) | Versions as the backup rules say; a deleted profile 30 days more. A note that a profile was removed stays with the account | You and the administrators | No | The backup rules, removing a deleted profile, deleting the account |
| What each computer reports about your profiles: the name of the profile on that computer, when it last synced, whether the browser is open, how many conflicts wait | So the website can show how your computers stand | Needed to give you the service (GDPR art. 6(1)(b)) | Database (Cloudflare D1, EU) | The latest report only; goes with the profile or the account | You and the administrators | No | Removing the profile, deleting the account |
| Your encryption keys, locked so that only your computers or your recovery key can open them, and which computer has which | So a new computer can read your data | Needed to give you the service (GDPR art. 6(1)(b)) | Database (Cloudflare D1, EU) | As long as the account | The server stores them but cannot open them | Yes | Starting over, deleting the account |
| Keyed fingerprints of a computer's hardware (network card, disk, mainboard), never the numbers themselves | So a computer an administrator blocked cannot simply connect again | Legitimate interest: keeping the service safe and working (art. 6(1)(f)) | Database (Cloudflare D1, EU) | While connected, and 90 days after removal. A block keeps its own copy until it is lifted | Nobody sees the fingerprints | Partly | The clean-up after 90 days, lifting a block, deleting the account (a block stays, without your account) |
| A one-time code mailed to you before you delete your own account: a keyed fingerprint of it, when it was asked for and how often it was tried | So that nobody else can delete your account from a browser you left signed in | Needed to give you the service (GDPR art. 6(1)(b)) | Database (Cloudflare D1, EU) | A day at most | Nobody | Yes | The nightly clean-up, or deleting the account |
| How much storage your account uses, per day, and how many versions were saved today | Storage limits and graphs | Legitimate interest: keeping the service safe and working (art. 6(1)(f)) | Database (Cloudflare D1, EU) | Daily figures 400 days; the daily counter 2 days | You and the administrators | No | The nightly clean-up, deleting the account |
| A problem report you send: what you wrote, when it happened, and what the program says about itself around then (version, system, browsers and their versions, profile names and the computer's name unless left out, the state of the sync, cleaned log lines). Never keys, passwords, addresses of pages, titles or what you sync. Unlike synced data it is not encrypted | So that the administrator can find the fault | Your consent, which you can take back at any time (art. 6(1)(a)) | Database (Cloudflare D1, EU) | 90 days | The administrators (and you: the list on the website, and the download of your data) | No | The nightly clean-up after 90 days, an administrator, or deleting the account |
| What your account uses of the server, per day: numbers of requests, database rows and file operations, the time spent, mails sent and log entries. Numbers only, nothing about what you sync | To see what running the server costs, per account | Legitimate interest: keeping the service safe and working (art. 6(1)(f)) | Database (Cloudflare D1, EU) | Daily figures 13 months | The administrators (and you, in the download of your data) | No | The nightly clean-up, deleting the account |
| Backup rules and groups your profiles belong to, and waiting changes to them | To know which versions to keep | Needed to give you the service (GDPR art. 6(1)(b)) | Database (Cloudflare D1, EU) | As long as the account; past changes 7 days | You and the administrators | No | Deleting the account |
| A log of changes: who did what and when (email address of the person or the computer's id) | Security: to see who changed what | Legitimate interest: keeping the service safe and working (art. 6(1)(f)) | Database (Cloudflare D1, EU) | 12 months. When an account is deleted its lines stay until then, without the person | The administrators | No | The nightly clean-up; deleting the account removes the person from the lines |
| That an account was deleted: counts, times and the administrator | To finish a deletion and to show it happened | A legal duty (art. 6(1)(c)) | Database (Cloudflare D1, EU) | No time limit; addresses and ids are cleared when it is done | The administrators | No | Not deleted |
| What a computer's own check found: fixed codes (for example 'background sync is not running') and since when. No text, names or addresses | To tell you when foxsync on a computer does not work | Needed to give you the service (GDPR art. 6(1)(b)) | Database (Cloudflare D1, EU) | The latest report only; goes with the computer | You and the administrators | No | With the removed computer, or deleting the account |
| Diagnostics, only if you say yes: what failed or was slow, with versions, system, browser, counts and durations from fixed lists. No file names, addresses or texts | To find and fix faults | Your consent, which you can take back at any time (art. 6(1)(a)) | A separate database (Cloudflare D1, EU) | Events 14 days (database recovery can bring deleted rows back for up to 30 days). Your answer: as long as the account | The administrators | No | Switching diagnostics off, the nightly clean-up, deleting the account |
| The server's own settings: mail account (password locked), who is responsible, release settings, random secrets. Holds the address of the administrator who changed a setting | To run the server | Legitimate interest: keeping the service safe and working (art. 6(1)(f)) | Database (Cloudflare D1, EU) | Until changed or removed | The administrators | Partly | An administrator; deleting that account removes their address |
<!-- /table -->

On your own computer and in your browser, and who else receives something: see the page on the server.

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

## What Chrome-family profiles add to the encrypted data

The ids and names of extensions installed from a store, and of the active store theme, travel inside the encrypted
profile data ([section 112](design/112-store-installs.md)), as does each browser's history. So do, for history between
different browsers ([section 115](design/115-history-across-browsers.md)), the choice and marks of deleted visits: a
hash of address and time and the day, kept at most 90 days, so that what was deleted is not passed on. The server can
read none of this. A computer keeps the same marks and a record of the visits it has had (90 days). Extensions
themselves are fetched by the browser from its store.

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
