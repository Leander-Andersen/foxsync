# Privacy: invitations and mail

What a foxsync server stores when an administrator invites people, why, and for how long. This page covers invitations
and mail only. It describes the software; whoever runs a server decides the rest and answers for it. It is not legal
advice.

## What is stored

| What | Why | Kept |
|---|---|---|
| The invited email address (and a second one, if the person may sign in with either) | to give that person, and nobody else, an account at the first sign-in | used: as long as the account; withdrawn or expired (after 30 days): 90 days more |
| The name from the invitation or the file | to name the account | as above |
| Who invited, when, and what became of the mail (sent, or why not) | so an administrator can see and repeat it | as above |
| The addresses on the Cloudflare login list | Cloudflare lets only these reach the website | until foxsync takes off what it added, or an administrator removes it |
| Which addresses foxsync put on the login list | so that it takes off its own entries and no others | as long as the entry is on the list; for a list that is not connected any more, 90 days at most: less when it is connected again, an administrator has the page forget it, or the account is deleted (the deletion then says once which entry to remove at Cloudflare by hand) |
| An address attached to an account that still has to go on the login list | to do it | until it is on the list |
| The Cloudflare token given on the Invitations page (encrypted), with the account and list it is for | to change the login list | until an administrator disconnects |
| An address waiting to be taken off the login list | to do it | until Cloudflare answers. If the three login list secrets are removed from the server, or Cloudflare refuses the removal, it stays until an administrator removes the entry at Cloudflare and the secrets are back |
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
