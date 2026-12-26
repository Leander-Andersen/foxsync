## 92. Ways back that the pages offer

Three places where the right action existed and no page led to it.

**A deleted synced profile** (section 24). It can be brought back until it is removed for good, 30 days after the
delete or at once with Delete now (section 93). Until then its data counts towards storage, and retention thins its
older versions like those of any profile.

- The overview lists **Deleted profiles** under the profiles, only when there is one. With nothing but deleted profiles
  the list stands above the beginner's steps. Since 0.13.0 it sits behind a closed line (section 94).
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

### The smaller ones

- **Paused** (this computer, or the whole account) is a banner on the overview with **Resume**: this computer only in its
  own app (`POST /local-api/resume`, the CLI's `foxsync resume`), the account there and on the website. No green "in
  sync" line while either holds.
- **Deleted and restored.** The computer reports its links again as soon as it unlinks, so nothing calls the folder in
  sync. When the profile is live again the notice offers **Link again**: the ordinary link with "merge", so nothing
  changed since is overwritten. Before the computer has noticed a delete, the overview says so instead of showing the
  beginner's steps.
- **A denied sign-up** can be approved after all; the audit line says it had been denied. The 24 hours only hold back
  asking again.
- **Words.** What a person can click comes first, the command in brackets. Links to the website are built from the
  configured server and only http(s). Two computers with one name show their key fingerprint. A full storage says to
  delete profiles **and** choose Delete now, since only removal frees storage. The code lifetime without an `expires_at`
  is one constant (`ENROLL_CODE_MINUTES`).

Tests: `ui/tests/deadends-small.mjs`, run by `scripts/e2e-deadends-small.sh`; `worker/test/workers/signupdenied.test.ts`.

### Left over, done after

- "Connect again" from the key or account step can be left (**Go back**, `setup/cancel`) while the earlier approval
  works (`can_go_back`). A paused computer has **Resume** on its Settings page too.
- Settings shows **Install** whenever another text sends the person there for it: a noted release, a refused upload
  ("must update first"), or a target that waits for the person.
- A page left open after the program ended, or after the website's sign-in ran out, says how to get a working one. A
  certificate that is not valid at the computer's date names the clock.

Tests: `ui/tests/leftovers.mjs`, run by `scripts/e2e-leftovers.sh`; `localui/clock_test.go`.
