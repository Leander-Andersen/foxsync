## 92. Ways back that the pages offer

Three places where the right action existed and no page led to it.

**A deleted synced profile** (section 24). Nothing removes one: there is no end date for undo, and its data keeps
counting towards storage. Retention thins its older versions like those of any profile.

- The overview lists **Deleted profiles** under the profiles, only when there is one. With nothing but deleted profiles
  the list stands above the beginner's steps.
- The confirmation after a delete stays until dismissed and has **Undo**, which works from any page.
- Undo needs the signed-in person (a computer can read the list, `GET /api/profiles/deleted`, and nothing more). The local
  page therefore lists them through `GET /local-api/deleted-profiles` and links to the profile's page on the website.
- An administrator sees them in the account's details. Only the account's own people can undo.

**A recovery key on a computer that is set up.** The local Account page has **Enter recovery key** (the walkthrough's
field and checks, `views/RecoveryKey.tsx`), opened by `#/account?enter=key`. Every "this computer lacks a key" text links
there; on the website, which never takes a key, the text says where in the app it is done. After a merge of accounts this
is how a computer gets the second key when no other computer has it.

**Showing the recovery key without the server.** `POST /local-api/recovery-key` reads this computer's keyring, as
`foxsync recovery-key` does; the server is only asked which key is primary (5 s). So a revoked computer, a disabled
account and an unreachable server can still show it, with the same confirmation. When the overview cannot be loaded the
Account page shows what is known locally, and Uninstall offers **Show recovery key** next to deleting the key. The key is
in that one answer only: not in the address, a log or a request to the server.

Tests: `ui/tests/deadends-pages.mjs`, run by `scripts/e2e-deadends-pages.sh`.
