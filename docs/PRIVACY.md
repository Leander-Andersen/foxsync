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
| Lines in the audit log with the address | to see who was given access | as long as the audit log is kept |
| The mail server's name, user name, sender, and its password (encrypted) | to send the invitations | until an administrator removes them |

Deleting an account removes its invitations too.

## A file of people

A file chosen under "Invite from a file" is read in the administrator's browser and is not uploaded. Only the addresses
and names that are invited are sent to the server. To show which are known already, the preview asks the server about
the addresses; that stores nothing.

## Who else receives it

- **Cloudflare** holds the login list and checks each sign-in against it.
- **The mail server the operator chose** receives each invitation: the invited address, the inviting administrator's
  address, the address of the website and the date the invitation ends. The mail contains nothing secret.

foxsync is built to keep its data at rest in the EU (DESIGN section 1; the database and file storage are created with the EU jurisdiction).
