# Deploying foxsync

A runbook for the owner. Nothing in it is done for you. Every step runs on your own machine or in
your own Cloudflare dashboard, and every step is yours to run or skip.

Assumptions: your Cloudflare account, domain `foxsync.example.org`, a
checkout of this repo, Node 24, Go (`~/.local/go/bin`) and `openssl` 3.x.

Everything here is public-safe except two things you keep private: the **release signing key**
(step 8) and the **recovery key** that the first device prints once (step 10). Neither goes into the
repo, a chat, a ticket or a screenshot.

## 0. Before you start

1. wrangler needs to know which account to use. Set it in the shell you run the commands from (look
   the id up in the Cloudflare dashboard; do not write it into any file in the repo):
   `export CLOUDFLARE_ACCOUNT_ID=<your account id>`
2. Log in once: `cd worker && npx wrangler login`.
3. Run the checks first, all from the repo root:
   - `cd ui && npm ci && npm run unit && npm run build`
   - `cd worker && npm ci && npx tsc --noEmit && npx vitest run`
   - `cd agent && go vet ./... && go test ./...`

## 1. Create the EU storage

All data stays in the EU (DESIGN section 7). Do not use KV.

1. R2 bucket: `cd worker && npx wrangler r2 bucket create foxsync-blobs --jurisdiction eu`
2. D1 database: `npx wrangler d1 create foxsync --jurisdiction eu`
   It prints a `database_id`.

## 2. Put the D1 id in the config

1. Edit `worker/wrangler.toml` and replace `REPLACE_AFTER_CREATE` with that id. A database id is
   not a secret; commit it.
2. Leave the `jurisdiction = "eu"` line of the R2 binding as it is.

## 3. Database migrations (automatic)

Nothing to run. The Worker applies the SQL files in `worker/migrations/` itself, once per isolate, before it
touches D1 (first request or first cron run after a deploy). It records them in wrangler's own `d1_migrations`
table, so a database you already migrated by hand is recognised and only new files run. If a migration fails
the Worker answers 503 `schema_migration_failed` (details in `wrangler tail`) and retries on the next request.

- If the database already holds devices or profiles (a single-user install from before accounts), 0003 puts all
  of them, their key and their blobs into one account named `default`. After deploying, a bootstrap admin
  attaches their email to it: admin view, account `default`, add identity.
- Optional, the manual path (gives the same result, either order works):
  `cd worker && npx wrangler d1 migrations apply DB --remote`
- Rules for new migration files: forward-only and additive, never edit one that has shipped, and the PREVIOUS
  Worker version must keep working on the new schema (add tables, columns and indexes; split a breaking change
  over two releases: first make the code tolerate both, later drop the old thing). Add the file to
  `worker/src/migrations.ts` (a test fails if you forget).
- Before a risky migration, note the time: D1 Time Travel can restore the database to any minute of the last
  30 days (`npx wrangler d1 time-travel restore DB --timestamp=<unix or ISO>`).

## 4. Custom domain `foxsync.example.org`

The `example.org` zone must be in the same Cloudflare account.

1. Add this to `worker/wrangler.toml`, at the TOP level (above the first `[[rules]]`/`[assets]`
   table, otherwise TOML puts it inside that table and wrangler ignores it):
   ```toml
   routes = [{ pattern = "foxsync.example.org", custom_domain = true }]
   workers_dev = false   # only the custom domain serves the Worker
   preview_urls = false
   ```
2. Deploy once (step 6 does this). Cloudflare creates the DNS record and the certificate itself.
   Or add the custom domain in the dashboard: Workers & Pages, foxsync, Settings, Domains & Routes.

## 5. Cloudflare Access and the admin secret

The Worker refuses everything under `/app/` unless a valid Access token arrives, and it only accepts a token
whose AUD is the one configured below. Until you finish this step `/app/*` answers `503 access_not_configured`,
which is the safe state. Several people can have accounts (DESIGN section 14); Access only proves who they are,
the Worker decides what they may do.

1. Zero Trust dashboard, Access, Applications, Add an application, Self-hosted.
2. Application 1, name `foxsync`. One destination on the domain `foxsync.example.org`: path `/app/*`
   (nothing else). Policy: action **Allow**, with the people who may even reach the sign-up page. Use the
   login methods or email domains you trust; anyone who passes becomes a sign-up request that an admin
   still has to approve. Do not add a Bypass policy to this application.
3. Application 2 (so a wildcard or catch-all Access app cannot swallow the public paths), name
   `foxsync-public`, self-hosted, destinations on `foxsync.example.org` with paths `/install.sh`, `/install.ps1`, `/doctor.sh`, `/doctor.ps1`, `/policy`,
   `/agent/*`, `/api/*` and `/privacy`. Policy: action **Bypass**, include **Everyone**. These are reached by the
   installer and by devices, which authenticate with bearer tokens (devices) or are public signed content.
   Add the path `/privacy` to application 2 as well: it is the privacy notice, which anybody must be able to read
   before signing in. This step is needed whenever an Access application covers the whole domain, and does no harm
   otherwise. After the deploy, open `https://foxsync.example.org/privacy` in a private window: the notice must show
   without a login.
4. Save. Open application 1 and copy two values:
   - the **team domain** (Zero Trust, Settings, Custom Pages shows `<team>.cloudflareaccess.com`)
   - the **Application Audience (AUD) tag** of application 1 only
5. Put them in `worker/wrangler.toml`, `[vars]`:
   ```toml
   ACCESS_TEAM_DOMAIN = "<team>.cloudflareaccess.com"
   ACCESS_AUD = "<the aud tag of application 1>"
   ```
   Neither is a secret. Leave `DEV_BYPASS_ACCESS = "false"`.
6. Set the bootstrap admins. These are comma separated emails, are always admins, cannot be removed in the
   GUI and are the break-glass path. They are personal data, so they are a secret and never go into the repo:
   `cd worker && npx wrangler secret put BOOTSTRAP_ADMINS` and enter e.g. `you@example.org,spare@example.org`.
   (For local `wrangler dev` put `BOOTSTRAP_ADMINS=...` in `worker/.dev.vars`, which is gitignored.) The dev bypass needs `DEV_BYPASS_ACCESS=true`, `DEV_BYPASS_LOCAL_ONLY=this-is-a-local-dev-server` and an empty `ACCESS_AUD=` together (`wrangler.toml` carries the production AUD, so override it in `.dev.vars`); never put either in `wrangler.toml`.
7. After the first deploy: open `/app/` and sign in with an admin email. You have no account yet, so press
   "request account", then in the admin view approve your own request (it creates your account).

## 6. First Worker deploy

1. Build the GUI the Worker serves: `cd ui && npm ci && npm run build`
2. Deploy: `cd worker && npx wrangler deploy`
3. Check: `curl -s https://foxsync.example.org/policy | head -c 200` shows the policy, and
   `curl -si https://foxsync.example.org/app/api/session` shows 401/302 and not data.
   Opening `https://foxsync.example.org/app/` in a browser asks you to log in with Access.

## 7. Check which signing state you are in

The repository's `agent/internal/release/pubkey.pem` is the maintainer's public key. On your own deployment, until you
replace it with your own key (next step), your Worker has no release it can verify:
since 0.7.1 the Worker answers 503 `release_unverified` for everything under `/agent/`, `install.sh` refuses to
install, and agents refuse to self-update (they log why). The next step ends that.

## 8. Generate the release signing key (once)

1. On a trusted machine: `bash agent/scripts/gen-signing-key.sh`
2. It writes the PRIVATE key to `~/.config/foxsync-release/signing.pem` (mode 0600, outside the
   repo; the script refuses a path inside the repo) and the PUBLIC key to
   `agent/internal/release/pubkey.pem`.
3. Back the private key up somewhere safe (a password manager attachment or an encrypted drive). If
   you lose it, installed agents can never be updated again, because they trust only this public key.
   If it leaks, anyone who can also write to your R2 bucket can ship code to your machines.
4. Commit only `agent/internal/release/pubkey.pem`, then redeploy the Worker (step 6.2): the Worker
   bundles that file and injects it into `install.sh`.

## 9. First release upload

1. `FOXSYNC_SIGNING_KEY` defaults to `~/.config/foxsync-release/signing.pem` (must be mode 0600).
2. `bash agent/scripts/release.sh 0.3.3`
   It builds the GUI and the three static binaries with that version, writes
   `agent/dist/agent/manifest.json`, signs it, verifies the signature against `pubkey.pem`, builds, checks and
   signs the installers (the MSI and three .debs; needs `apt install wixl msitools`), and PRINTS the upload
   commands. It does not upload.
3. Keep `agent/dist/agent/` for every release you ship (it holds that version's manifest and
   signature, which you need for a rollback, step 14).
4. Upload. Either run the printed `npx wrangler r2 object put ... --remote` commands from
   `worker/` yourself, or `bash agent/scripts/release.sh 0.3.3 --upload`. The order is: the
   programs, the installers, `installers.json.sig`, `installers.json`, then the manifests with
   `agent/manifest.json` last. Since 0.7.1 the Worker verifies the signature of
   `agent/manifest.json` against the bundled key before it serves anything under `/agent/`, so for the second
   between the last two uploads (old manifest, new signature) it answers 503 `release_unverified`; that is expected.
5. Check:
   `curl -s https://foxsync.example.org/agent/manifest.json` and
   `curl -s https://foxsync.example.org/agent/manifest.json.sig`.
   For a minimum supported version set `MIN_VERSION=0.2.0` when you run `release.sh`.

## 10. Install the first device

1. On that machine run: `curl -fsSL https://foxsync.example.org/install.sh | sh`
2. The installer fetches the manifest, verifies the signature (openssl 3 present) and the sha256,
   installs `~/.local/bin/foxsync`, installs the background service (it waits quietly until the device is set up),
   the application-menu entry and, in a graphical session, the status icon.
3. In a graphical session the installer opens the GUI, which walks through the rest: it shows an approval
   code (a new one is requested by itself when it expires), you open the approval page behind Access and
   approve it there (the code is the same as the one on the screen). On the very first device the GUI creates the
   account key and shows the **recovery key once**; write it down and keep it offline, it is the only way to read your
   data on a new device without another device's help. Then you choose the profiles to sync.
   (The installer does not ask "Is this the first device?"; the server tells whether the account already has a key.)
4. Without a graphical session (SSH, a server, or `FOXSYNC_NO_GUI=1`) the installer finishes in the terminal when one
   is available: `foxsync enroll --if-needed` prints a code and a **Key fingerprint**, you approve the code on the
   approval page, and it prints the recovery key once on the first device. The terminal renews an expired code
   by itself (up to three times). With no usable terminal it only prints the GUI address (`foxsync gui --server ... --no-open`).

## 11. Every further device

1. Run the same install command.
2. Approve the code in the GUI (Devices).
3. Give the new device the master key, either:
   - on an already enrolled computer run `foxsync ui`, open Devices, press **Share key**, and type
     the **Key fingerprint** that the new device printed (or shows under `foxsync status`). The
     GUI refuses a fingerprint that does not match the key the server lists, which would mean the
     server swapped the key; do not override that. Or
   - on the new device: `foxsync unlock --recovery-key <key>`.

### Installers (from the first release built with them)

A person downloads a file under Computers instead of running the command. For many computers, Admin, **Installers**
(or `foxsync admin installers`) shows the files with the commands for this server:

- **Installing with Intune or any other management tool? Use the MSI.** The .exe is for one person who opens it
  themselves: started by such a tool it would install for the wrong user.
- **Windows:** `msiexec /i foxsync-<version>.msi /qn SERVER=https://your.server`, or the policy value `ServerUrl`
  (text) in `HKLM\Software\Policies\foxsync`. `msiexec /x foxsync-<version>.msi /qn` removes the starter only: each
  person's own copy stays and goes on syncing until it is removed as that person
  (`"%LOCALAPPDATA%\foxsync\foxsync.exe" uninstall --yes`).
- **Debian and Ubuntu:** `apt install ./foxsync_<version>_amd64.deb`; the server's address for everybody is one line in
  `/etc/foxsync/server`.
- Every person still opens foxsync, connects the computer, saves or receives the key and chooses what to sync.
- AppLocker's usual rules block programs in a person's folder, and Smart App Control does not start unknown programs
  (the files are not code-signed).
- **Intune and other management tools:** upload the MSI with the argument `SERVER=https://your.server`. Intune is not
  yet tested.

## 12. Connect Workers Builds (optional, later)

After this, a push to `main` deploys the Worker by itself. Only do it when you are happy that
`main` is always deployable.

1. Dashboard, Workers & Pages, foxsync, Settings, Builds, Connect, pick the GitHub repo.
2. Root directory `worker`. The GUI is built by the build step, because `ui/dist` is not committed:
   - Build command: `cd ../ui && npm ci && npm run build && cd ../worker && npm ci`
   - Deploy command: `npx wrangler deploy`
3. Production branch `main`. Every push to `main` now deploys. Releases of the **agent** are not
   part of that: they are separate (step 9) and never happen by pushing code.
4. Pushing a change to `agent/internal/release/pubkey.pem` redeploys the Worker with that key.

## 13. Routine release

1. Bump nothing in the code; the version comes from the argument: `bash agent/scripts/release.sh <x.y.z>`
2. Upload (step 9.4). Agents check once a day, install a newer signed release, keep the old binary
   as `foxsync.prev`, and restart the service.
3. Watch for problems for a day before you tell anyone else.

## 14. Rolling back a bad agent release

Pick the fastest option that fits.

1. Stop the spread right away. In `policy/default.json` set `"auto_update": false` and push (or
   deploy the Worker). Agents re-read the policy within the hour and stop self-updating. Machines
   that have not updated yet stay where they are. Set it back to `true` later.
2. Stop new installs and slow updaters: republish the previous version's `manifest.json` and
   `manifest.json.sig` (from your saved `agent/dist/agent/` of that release) with the two `r2 object
   put` commands. Upload that release's binaries again first (`agent/<version>/foxsync-linux-*` from the
   same folder): since 0.9.0 the daily cron deletes every `agent/<version>/` that is not the published
   version once it is a day old, so R2 only holds the current release. Machines that already moved to the bad version will NOT go back by themselves,
   because agents refuse downgrades.
3. Fix machines that already updated, in this order of preference:
   - ship a fixed newer version (`release.sh <bad+1>`), which everyone takes automatically; or
   - on a machine: `foxsync update --rollback` puts the previous binary back; or
   - on a machine: `foxsync update --allow-downgrade` with the old manifest published.
4. Keep the signing key private through all of it. Never re-sign an old version under a new number.

## Going back to 0.12

A 0.12 Worker does not know backup groups or changes that wait a day. Cleaning up by its own rules would delete versions
that 0.13 keeps.

1. Go back only to **0.12.0-b.7 or later**. Anything older prunes with the default and the account values in its first
   night, whatever you set before.
2. Nothing else needs doing. That Worker sees the row `prune_rules` and cleans up nothing: no nightly prune, and "Run
   cleanup now" answers "A newer foxsync set the backup rules; nothing is cleaned up until this server is updated".
   Computers go on syncing.
3. An account that reaches its storage limit is refused uploads, because nothing is freed for it. Raise that account's
   limit (Admin, Accounts, the account), or go forward to 0.13 again.

Only if the older Worker is to clean up again, and you accept that it does so by its own rules:

1. Take back every waiting change, or wait until none is listed (merges cannot be taken back: wait a day).
2. On the older Worker, under Admin, Backup retention: set every rule of the default to 0 (keep everything) and the
   storage limit to the highest any group or account had. Clear the own values of every account that has a profile in a
   group, or set them to 0, and raise own limits that are lower than the account needs.
3. Look at the preview on that page: it must say that 0 snapshots go. It counts with that Worker's rules, so it is exact.
4. Then remove the mark:
   `cd worker && npx wrangler d1 execute DB --remote --command "DELETE FROM server_settings WHERE key = 'prune_rules'"`
5. Loosen or tighten from there as you like. Going forward to 0.13 later brings the groups back, and the first change
   there writes the mark again. Before going back a second time, check that the row is there.

## Going back to the previous Worker

Roll back only when no deletion of an account is under way:
`SELECT COUNT(*) FROM account_deletions WHERE state <> 'done'` must be 0 (D1 console of the database). What the older
Worker would do to a half-deleted account, what to avoid if you rolled back all the same, and the ten-minute cron to
delete under Settings, Triggers: DESIGN section 95, "Before rolling the Worker back". The same section of 93 covers a
start over with a new key.

## Recommended Cloudflare WAF rate limits (0.7.1, you configure them)

The Worker limits enrollment starts itself (10 pending per IPv4 address or IPv6 /64, 30 per /24 or /48), but the
public endpoints still cost a D1 query or three per request, so rate-limit them at the edge too. The Worker does
not configure anything in Cloudflare; this is for you to set up in the dashboard (Security, WAF, Rate limiting
rules) for the zone `example.org`:

| Rule | Expression | Characteristics | Limit | Action |
|---|---|---|---|---|
| foxsync enroll | `http.host eq "foxsync.example.org" and starts_with(http.request.uri.path, "/api/enroll/")` | IP (for IPv6 Cloudflare counts the /64) | 20 requests per 10 minutes | Block 1 hour |
| foxsync token | `http.host eq "foxsync.example.org" and http.request.uri.path eq "/api/token"` | IP | 60 requests per 10 minutes | Block 10 minutes |

Polling is about one request per 5 seconds for at most 10 minutes (about 120 `/api/enroll/poll` calls), so
if you also want a poll limit give it a higher number, or leave `/api/enroll/poll` out of the first rule.
Do not put these rules on `/api/blobs`, `/api/profiles` or `/app/`: a sync legitimately makes many calls.

Optional: a Worker secret `IP_HASH_SALT` (any random string, `npx wrangler secret put IP_HASH_SALT`) is used as the
salt for the stored enrollment IP hash. Without it the Worker generates a random salt once and keeps it in D1
(`server_secrets`); nothing needs doing.

## Quotas and the approval preview (0.8.0)

Migration `0010_quotas.sql` is applied by the Worker itself on its first request (section 3); nothing to run. After the
deploy:

- **Nothing to configure.** Every account gets 20 GB of stored data and 2000 commits per UTC day. The usage shows on
  each account's Account page; an administrator can change one account's storage limit under Admin, Accounts, the
  account, "Storage limit" (the change is in the audit log).
- **The nightly cron** (03:17 UTC, already configured) now also corrects the per-account usage counters. If you ever
  want it to run by hand: Cloudflare dashboard, Workers, foxsync, Triggers, Cron, "Trigger".
- **Country in the approval preview** comes from Cloudflare (`request.cf.country`); it needs no setting. It is empty on
  `wrangler dev`.
- If you use a Cloudflare rate-limit rule on `/app/api/`, keep `/app/api/enrollments/preview` out of the strict rule:
  the Worker already limits wrong codes per person (10 in 10 minutes).

## Invitations: mail and the Cloudflare login list (0.13)

Two locks stay in place: **Cloudflare Access** decides who reaches the website, **foxsync** decides who has an account.
An invited address gets its account at its first sign-in. Everything below is optional: without mail, you tell people
the address of the page yourself; without the login list, the Invitations page shows which addresses to add by hand.

Keep this order. It locks nobody out, because the old Access rule stays until the new one has been tried.

1. Deploy this version first (the Worker makes its own database changes).
2. Mail (optional). Make the Worker secret that stored passwords and API keys are sealed with:
   `openssl rand -base64 32`, then `cd worker && npx wrangler secret put SETTINGS_KEY`. Keep a copy in your password
   manager. Then fill in Admin, Mail and send the test mail. "How to send" is SMTP (any provider) or the smtp2go API.
   For smtp2go: verify your sender domain there, and make a key only for foxsync that may only send (`/email/send`).
   smtp2go then processes the invited addresses: see [PRIVACY.md](PRIVACY.md), and check their data processing terms
   and your account's region yourself.
3. Admin, Invitations, **Connect Cloudflare** (needs the `SETTINGS_KEY` of step 2; the page makes one without a
   terminal if it is missing). The page links to Cloudflare's token page: one permission only, **Account, Zero Trust,
   Edit**; Account Resources: only this account; give it an end date; no client IP filtering (a Worker has no fixed
   address). Paste the token, choose your list of **user emails** or let foxsync make one named `foxsync-people`. The
   token is stored sealed with `SETTINGS_KEY` and shown nowhere again.
4. Press **Check now** (it runs by itself after connecting) and **Add** the missing addresses, your own included.
5. The Access application for `/app/*`: **add** an Allow policy that includes the emails in that list (the "in list"
   choice of the email selector), **beside** the present policy. Do not remove the present one yet.
6. Invite a second address of your own and sign in with it in a private window. Only then remove the old Access
   policy, if you want to. Keep a rule that lets your own administrator address in without the list.

<details>
<summary>By hand instead: three Worker secrets</summary>

For a server without the page's connection, or to keep the token out of the database. All three set, they **win** over
whatever the page was told, and the page says so. Make the list (Zero Trust, **Lists**) and the token (My Profile, API
Tokens, Custom token, as in step 3) yourself, then in `worker/`: `npx wrangler secret put CF_LIST_TOKEN`,
`npx wrangler secret put CF_ACCOUNT_ID`, `npx wrangler secret put CF_LIST_ID`.

To move such a server to the page: delete the three secrets, then at once connect the **same** list on the page. foxsync
keeps knowing which entries it added. Invite nobody in between.

</details>

**What the token can do if it leaks.** "Zero Trust, Edit" is the narrowest permission that can change a list, and it
covers the whole Zero Trust account: every list and the Gateway settings. A thief could let anybody through Access to
this site and to any other whose policy uses a list. So: the token is a Worker secret, or sealed in the database under one,
it has an end date (the page warns 14 days before), and if you suspect a leak, roll it, give the new one and press
Check now. A stranger on the list still has no foxsync account.

**Good to know.** A list holds 1,000 entries on the standard plans; a person with two addresses uses two. foxsync takes
off only entries it added itself (withdrawn or expired invitation, deleted account). Somebody removed from the list stays
signed in to Cloudflare Access until that sign-in ends; foxsync itself refuses a disabled or deleted account at once.
Mail is sent within the limits set under Mail; the server goes on every ten minutes when no page is open.

## Diagnostics channel (removed in 0.10.9)

The temporary developer diagnostics channel of 0.3.3 is gone from the agent and the Worker. Migration
`0013_drop_diag.sql` drops its table on the first request after the deploy. Agents older than 0.10.9 still try to send
once per run: the Worker answers 404 and those agents stop sending until they restart (no errors are shown).

## Diagnostics (optional)

The module of [section 101](design/101-diagnostics.md) has its own database. Without it nothing is asked, shown or sent.

1. `npx wrangler d1 create foxsync-diag --jurisdiction eu` (in `worker/`).
2. In `worker/wrangler.toml`, put the printed id into the `DIAG_DB` block (to leave the module off, remove the block).
3. Deploy. The Worker makes its tables itself; Admin, Diagnostics then has the switch for the whole server.

To turn the module off for good, delete the `foxsync-diag` database, not only the binding: without the binding the
nightly cleanup stops and what is stored stays. Deleted rows can be restored with D1 Time Travel for up to 30 days
(7 on the free plan).

## Smart Placement

On in `worker/wrangler.toml` (`[placement]`, `mode = "smart"`): Cloudflare may run requests near the database instead of
near the person. Wrangler warns that the page's files then come from there too (`run_worker_first`): if the website gets
slower for people far away, turn it off by removing the two lines and deploying.

## Server logs

`worker/wrangler.toml`, `[observability]`: request logs, traces and Issues are on, for every request, without query
strings. They are read in the Cloudflare dashboard (Workers & Pages, foxsync, Observability), or with its query API or
MCP server and a token with the permission **Workers Observability: Read**. What is in them: [PRIVACY.md](PRIVACY.md).

- **Off:** set `enabled = false` under `[observability.logs]`, `[observability.traces]` and `[observability.issues]`
  and deploy. A change made in the dashboard is undone by the next deploy.
- **Retention:** Cloudflare's, at most 7 days. Volume is billed by Cloudflare's observability pricing; a lower
  `head_sampling_rate` keeps fewer requests.

## Appendix: local check without touching Cloudflare

`cd agent && FOXSYNC_E2E_DIR=<scratch> FOXSYNC_BIN=$PWD/bin/foxsync bash scripts/e2e-all.sh [--quick]` runs
(in parallel lanes, see DESIGN.md section 19 "Testing") a local Worker (wrangler dev, local D1/R2) against throwaway profiles. Release and installer tests
use `release.sh <version> --upload-local <dir>` into that local state; see `agent/scripts/`.
