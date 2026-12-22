## 49. 0.11.0 update control: the computers follow the server

The administrator decides which foxsync version the computers run; the server knows what each computer runs; everything
the server hands out for updates is authenticated end to end.

### 49.1 Version reporting
Every request carries `user-agent: foxsync-agent/<version> (<os>; <arch>)` (`api.SetAgentVersion`). On device routes the
Worker stores the version and the time per device (`devices.agent_version`, `agent_version_at`, migration 0014; written
when it changes or at most once a minute). An older agent sends `foxsync-agent/0`, which leaves the column empty: the
views say "unknown (older than 0.11)". Shown in the web app (Devices table, Device page, Admin > Updates, "computers by
version"), by `foxsync devices` and in `/api/overview` and `/app/api/devices` (`agent_version`, `agent_version_at`).

### 49.2 The target version
- One row `update_target` (version, rollback flag, who, when). Without a row the target is the **newest plain release in
  R2** (when R2 has no plain one: the version in the legacy `agent/manifest.json`), so behaviour today is preserved. A
  test build `x.y.z-b.N` reaches the computers only when an administrator sets it. A stored target that is no longer in
  R2 falls back to the default and is flagged `stale`.
- R2 layout: every build is published under `agent/<version>/` with its own signed `manifest.json` and `.sig`
  (`release.sh`). Only a plain release also replaces the legacy `agent/manifest.json` (what 0.10.x agents and the
  installer fetch); a -b.N build never does. The versions an administrator can pick are those with a per-version manifest
  plus the version of the legacy manifest, **and only those whose manifest verifies** against the release key and names
  that version: an unsigned, tampered, foreign-signed or misplaced manifest is not available and is never the default.
  If the target's own manifest stops verifying, `/agent/manifest.json` serves the legacy manifest and announces its
  version (logged `agent_target_manifest_unverified`). The effective target and the R2 list are cached 30 s per Worker
  isolate (every device request asks for the target); a change by an administrator is visible in the isolate that took it
  at once and in the others within 30 s. Pruning keeps the legacy version, the target, the default and the newest four.
- The Worker adds `x-foxsync-target: <version>` (and `x-foxsync-rollback: 1`) to every device response and to the manifest
  endpoints. `GET /agent/manifest.json` and `.sig` serve the manifest **of the target** (the legacy file when there is no
  per-version one). So 0.10.x agents, which only know "fetch the latest manifest", and `install.sh` land on the target
  without any change. Each manifest is verified against the release key before it is served (fail closed); a binary is
  served when the manifest that vouches for its version verifies.
- Agent: the update check fetches `/agent/manifest.json`, verifies the signature (unchanged), requires that the manifest's
  version equals the announced target (`ErrTargetMismatch`), and installs exactly that: never a newer build it finds itself.
  The daemon checks as soon as the announced target changes (next request), else daily as before. `auto_update` keeps
  working: off (account, device or server policy) means the agent records "update available" and waits for the user.
- Set from the web app (Admin > Updates: "Use this version", "Back to the default") and the CLI
  (`foxsync update-target --set <version>`, `--clear`, `--json`; no flags lists the state). Audit entries
  `update_target.set|rollback|clear`.
- Known trust boundary: the CLI reaches the same code through device-token routes `/api/admin/update-target`, allowed
  for any device whose account has an administrator identity (bootstrap admin or `admins` row). A device of an
  administrator's account can therefore change the target; a signature still protects what can be installed (49.3).

### 49.3 Downgrades and the signed floor (AS-7)
- Decision (`release.Decide`): target equals installed: up to date; newer: install; older and not an explicit rollback:
  **stay** and report ("server target is older: not downgrading"); older with the rollback flag and not below the floor:
  install; below the floor: refuse.
- Every signed manifest carries `min_version`, the floor. `release.sh` sets it to the previous plain release (the highest
  plain git tag below the version), `--min-version <v|none>` or `MIN_VERSION` overrides. An agent remembers the highest
  floor it has ever seen (`update-floor` in its data dir; only rises; no expiry, releases can be months apart), refuses any
  manifest whose version is below it (`ErrBelowFloor`) and `Apply` re-checks before replacing the binary, also for
  `--allow-downgrade`. The floor is raised before the new binary is put in place, under a file lock
  (`update-floor.lock`), so the daemon, the CLI and the GUI cannot overwrite each other's higher value.
- The floor has a **built-in baseline**: `release.sh` compiles the release's `min_version` into every binary
  (`-X foxsync/internal/release.compiledFloor=`, `make cross MIN_FLOOR=`). The floor in force is
  `max(update-floor file, compiled floor)`; a missing, empty or corrupt file counts as the compiled floor (fail closed),
  so a computer that updated from 0.10.9 (which never wrote a floor file) still refuses to be rolled back below what its
  own build was released with. `foxsync update --rollback` (the kept `.prev` binary) is checked against the floor too, and
  refused when the previous binary is below it or cannot report its version.
- `release.sh` refuses to release when it finds no previous plain tag to use as the floor and `--min-version <v>` or
  `--min-version none` was not given explicitly. It always checks against the key embedded in the agents
  (`agent/internal/release/pubkey.pem`); there is no override.
- "Roll back" (web app and `foxsync update-target --set <v> --rollback`) marks the target as an explicit roll back. 0.10.x
  agents never downgrade, so a roll back only moves 0.11+ computers.
- The server can still point agents at any older **signed** release at or above their floor, only with the explicit flag;
  it cannot make an agent install anything below the floor or anything unsigned.

### 49.4 The signed server policy (AS-13)
- `GET /policy` serves exactly `JSON.stringify(policy/default.json)` with the detached signature in the header
  `x-foxsync-policy-sig` (base64 ed25519 over those bytes, made with the release key by `agent/scripts/sign-policy.sh`,
  which `release.sh` runs; the result is committed as `policy/default.json.sig` and bundled into the Worker; it is
  public-safe). Old agents parse the same JSON body and ignore the header. A release that changes the policy or the key
  must re-run `release.sh` (or `sign-policy.sh`), commit the `.sig` and deploy the Worker; while the file is empty no
  header is sent and 0.11 agents use their cached signed or embedded policy. **Every policy edit bumps `version`**:
  `release.sh` compares the policy with the one the committed `.sig` covers (the policy file at the last commit that
  touched the `.sig`) and `sign-policy.sh` refuses a changed policy whose version did not change.
- Agent (`engine.loadPolicy`): accept the server policy only with a valid signature over the exact bytes and a `version`
  not below the trusted one (the embedded policy's, or the cached signed policy's if higher); otherwise keep the last
  good cached **signed** policy (`policy.json` + `policy.json.sig`) that is not older than the built-in policy, else the
  embedded one, and warn once per reason. An unsigned cache from 0.10.x is not trusted, also not by the status lines
  (`engine.TrustedPolicy`). A build with the placeholder key never accepts a server policy.
- The per-account retention overrides (`account_retention`, `accounts.quota_bytes`, `worker/src/prune.ts`) are
  server-side retention only and are not part of `/policy`. The Worker shows the retention rules in force to a device as
  read-only information in the overview (`usage.retention`); the agent never uses them for decisions, and the `retention`
  block of the signed policy is the separate client-side default.

### 49.5 What the user sees
- Local GUI (Settings): this computer's version, the server target, and the state: up to date / updating / waiting for you
  / server target is older: not downgrading / refused (below the floor). The same lines in `foxsync status`
  (`version`, `server target`, `update state`) and `foxsync update [--check]`.
- Admin > Updates: target, published versions with their floors, roll back, computers by version.

### 49.6 Testing
- `release.sh --print-min-version` prints the floor a version would get. `e2e-release-lib.sh` makes a throwaway key,
  builds agents that trust it (`go build -overlay`), publishes signed per-version manifests into the scratch R2 and starts
  the scratch Worker with `RELEASE_PUBKEY` and `POLICY_SIG`. The owner's key is never read.
- `e2e-target.sh`: version reporting, target set to a test build (CLI) and the next one (web API), lowered target stays,
  roll back at the floor goes, below the floor refused (also with `--allow-downgrade`), a policy changed in transit
  rejected with the cached one kept, an agent built from the previous source tree (user agent `foxsync-agent/0`) landing
  on the target. `e2e-update.sh` was adapted to the signed policy (its proxy re-signs with the throwaway key).
- Go: `release` (Decide, floor, target mismatch, rollback), `policy` (VerifySigned), `engine` (loadPolicy), `state`,
  `api`. Worker: `updatetarget.test.ts`, `policysig.test.ts`.
- Compatibility: deploy the Worker first, then agents. New agents against an old Worker see no target header and follow
  the plain manifest. Old agents against the new Worker follow the target through `/agent/manifest.json`, send no
  version, never downgrade.

### 49.7 Channels

The administrator no longer has to set a target for test builds to reach the computers. Two channels, **one server
channel**, an administrator's per-account override for testing, and the old target becomes a **lock**. Computers
never choose: they follow the server.

- **main** = the newest plain release (what a computer without a lock followed before). **beta** = the newest published
  version of any kind (plain or `x.y.z-b.N`), **never below main**: when `0.11.0` is out it is both. The same
  availability rule as before applies: only a version whose manifest verifies counts (49.2). Pruning also keeps the
  beta version.
- **The server channel** is one setting for the whole server, `main` (default) or `beta`, set by an administrator:
  web app Admin > Updates ("Server channel"), CLI `foxsync update-target --channel main|beta` (administrator
  devices only, `PUT /api/admin/update-channel`; the web route is `PUT /app/api/admin/update-channel`). Stored in the
  one-row-per-setting table `server_settings` (migration `0021_server_channel.sql`, key `update_channel`; no row =
  main). Audited as `update_channel.set` with `{from, to}`. `GET .../update-target` returns it as `server_channel`.
- **The per-account override** (administrators only, for testing): `accounts.update_channel` (migration 0020, now an
  administrator-only column), `main`, `beta` or NULL = follow the server. Set from Admin > Accounts (the account detail
  has an "Update channel" card, the list a "Channel" column) with `PUT /app/api/admin/accounts/:id/update-channel
  {"channel": "main"|"beta"|null}`; audited as `account.update_channel` with `{from, to}`. There is no admin CLI for
  accounts, so this one is web only. **Users cannot change it**: `update_channel` was removed from the settings routes
  (`PUT /app/api/settings`, `PUT /api/settings`). A value sent there by an older agent or GUI is ignored (the rest of
  the save works, nothing is audited) and `update_channel` is no longer part of the settings answers,
  `/api/sync-config` or the overview.
- **Precedence on the Worker: lock > account override > server channel.** `effectiveTarget(channel)` takes the
  override of the requesting account (read with the device's token lookup, `DeviceCtx.updateChannel`), else the server
  channel (cached with the R2 list and the lock for 30 s per isolate; setting it drops this isolate's copy).
- **Response headers** on every device response: `x-foxsync-target` (+ `x-foxsync-rollback`, `x-foxsync-locked: 1`
  when the target is the lock) and `x-foxsync-channel: main|beta` (the effective channel of the device's account) with
  `x-foxsync-channel-source: server|account`. The manifest responses carry target/rollback/lock but not the channel.
- **The agent only remembers the channel**: `api.NoteTarget`/`SeenChannel` keep the last announced one (like
  `SeenTarget`), the update check stores it in the target note (`update-target.json`, `channel`, `channel_source`) and
  start-up restores it. `api.SetClientHeaders` echoes it as `x-foxsync-channel` on every request, so the
  unauthenticated `/agent/manifest.json` serves the same version the authenticated answers announced. Before the
  server has said anything, no header is sent. The update commands (`foxsync update`, `--check`, the GUI's check) ask
  the server one authenticated question first (`Updater.Before`, `GET /api/me`) so a channel change is known
  before the manifest fetch. The per-computer override (`update-channel-device` file, `state/channel.go`), the CLI
  flags `settings --update-channel` / `--device-update-channel`, the local GUI selects, `/local-api/settings/
  device-update-channel` and the channel in `sync-settings.json` are gone.
- **Unauthenticated requests** (`/agent/manifest.json[.sig]`, installers): the header `main|beta` selects that
  channel, no header or any other value = the **server channel** (no longer a hard "main"); the lock beats it. 0.10.x
  agents (no header; Go's default user-agent or `foxsync-agent/0`) keep getting the Linux-only manifest of the server
  channel's version (`agent.ts serveAgent`, unchanged), 0.11.0-b.1 and -b.2 send no header either: server channel.
- **0.11.0-b.3 (decision; b.1 and b.2 send no header):** b.3 computed the header from its own settings (the account default and a
  per-computer file). Its header is **advisory only and ignored**: `ignoresChannelHeader` (user-agent version 0.11.0-b.1 to
  0.11.0-b.3) makes the Worker serve such an agent the server channel on the manifest AND in its device answers (its
  account override is not applied either). Both agree, so the agent's manifest fetch and its device responses never
  name different versions (a local "beta" on a server on main cannot start a mismatch/flip loop of the daemon's target
  key); it simply follows the server. Newer agents' headers are honored on the manifest.
- Response of a **lock**: unchanged (`update_target` row, `/api/admin/update-target`, `x-foxsync-locked`). Admin >
  Updates shows the server channel, main, beta and the lock; `foxsync update-target` prints the same plus
  `server channel:`. Rollback flag and the signed floor (49.3) work as before; audit entries keep their names.
- **Status text everywhere** (CLI `status`, `update`, `update --check`, `settings`, the local GUI's Updates card, the
  web app): `main (server)`, `beta (server)`, `beta (set for this account by the administrator)`, `locked by the
  administrator to <v>`, `not known yet (this computer follows the server)`. The web app sidebar shows "Main vX · Beta vY"
  or "Locked to vZ" and "Computers follow main|beta".
- **Switching beta -> main never downgrades.** A computer on `0.11.0-b.2` whose channel becomes main (main = `0.10.9`)
  gets `ActStayOlder` (49.3): it stays, says "not downgrading", and moves on once main passes it (any plain `0.11.0`
  sorts above every `0.11.0-b.N`). Only a lock with the rollback flag downgrades.
- Tests: Worker `channels.test.ts` (resolution, header parsing, no header = server channel, server channel set/audit/
  admin-only/device route, account override set/audit/admin-only and ignored in user settings, precedence lock >
  override > server, device responses announce the channel and match `/agent/manifest.json` fetched with it, the
  b.3 rule, ui-config); Go `state/channel_test.go` (status text), `api` (channel remembered from answers and
  echoed), `release` (manifest fetch echoes it), `cmd/foxsync` (status text, flags gone); `e2e-target.sh` (server
  channel beta moves a computer without a lock, lock beats it, beta -> main stays, account override for one
  account, the flags are gone, old agent still lands on the lock); `ui/tests/manage.mjs` (no channel choice for
  users, admin controls work).

