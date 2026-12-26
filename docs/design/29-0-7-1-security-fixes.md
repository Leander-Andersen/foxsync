## 29. 0.7.1 security fixes (agent)

Findings of the agent security review (AS-n). Not done here: AS-1 (server-made account keys), AS-3 (manifest binding
and rollback), AS-13 (server policy) and AS-14 (tray bus): owner decisions or protocol changes. AS-7's installer part
is in the Worker.

- **AS-4 extension entries.** `ParseManifest` checks the `extensions.json` add-on object of each extension record:
  `id` (if present) equals the record's key, `location` is `app-profile`, `path` (if present) is
  `${FOXSYNC_PROFILE}/<safe relative path>`. Materialise runs the id read back from the local `extensions.json` through
  `ValidExtID` and the symlink-refusing `ResolveUnder` before building the `*.xpi` path to remove; an entry it cannot
  vet is kept untouched.
- **AS-10 modes.** `snapshot.ClampFileMode`: applied files are 0600, or 0644 when the entry had a group/other read bit;
  never executable, group/world-writable or setuid/setgid/sticky. Directories created under a profile are 0700.
- **AS-6 terminal and notifications.** `internal/textsafe`: `Clean` (C0, DEL, C1 including U+009B, bidi controls and
  line/paragraph separators become spaces), `Writer` (the CLI's `out` and `errw` are wrapped: everything but `\n` and
  `\t` from those classes is dropped, also across split writes) and `Markup` (Clean + `& < >` escaped). Names and
  messages from the server on one-line outputs are `Clean`ed. `notify.Send` and the daemon's `notify-send` call pass
  summary and body through `Markup`, so `<a href>` in a profile name is shown as text.
- **AS-15** The approve URL's `code` is `url.QueryEscape`d (GUI link and the CLI's "or open" line).
- **AS-9 diagnostics scrubber.** Also removes IPv4/IPv6 addresses (`<ip>`), `host:port`, `lookup <host>` and names under
  common TLDs (`<host>`), age secret keys, any 32+ character token-like run (`<blob>`), extension ids (`{guid}` and
  `name@host`, `<ext>`), and replaces every `"..."` quoted string (profile and device names arrive `%q`-quoted) with
  `"<name>"`. `RelFile` shows `extensions/<ext>.xpi` and `browser-extension-data/<ext>`. Still TEMPORARY (section 18).
- **AS-11 / AS-12.** The history merge's scratch files (decrypted `places.sqlite` copies) go to `<data>/tmp/foxsync-hist-*`
  (0700), removed after. `fsutil.MkdirPrivate` tightens an existing last component to 0700 when it is a real directory
  owned by this user and open to group/other (parents untouched, symlinks never followed); `State` tightens
  `config.json`, `keyring.json`, `device.key`, `refresh_token`, `master.key` and `ui-session.json` to 0600 the same way.
- **AS-5 locks.** `DeleteLocalProfile` (and so trash-from-notice), `RestoreTrash`, `RegisterStray`, `Link` and
  `Unlink` take the per-profile flock that push, pull and restore use (the mapping's own key when linked, else a
  path-keyed one). `config.json` is changed only through `State.UpdateConfig` (flock `config.lock`, fresh read, change,
  atomic write; `Engine.updateCfg` refreshes `e.Cfg`), so the daemon, CLI and GUI cannot drop each other's change. Every
  `profiles.ini` / Profile Groups store mutator in `discover` takes a per-root flock (`profiles-<hash>.lock` in the data
  dir) at its exported entry point; the unexported variants never lock, so they can call each other. Tests:
  `TestUpdateConfigDoesNotLoseConcurrentChanges`, `TestConcurrentRegisterProfileKeepsEveryEntry`.
- **AS-8 stale session.** `localui.ours` (Linux, via /proc): the pid in `ui-session.json` is alive and owned by this
  user, its `/proc/<pid>/exe` is a `foxsync*` binary (a `(deleted)` suffix after an update is ignored), and that process
  holds the LISTEN socket of the session's port (`/proc/net/tcp{,6}` inode against `/proc/<pid>/fd`). `Alive` and
  `sessionCall` require it, so a squatter on the port is never handed to the browser, never receives the token and the
  recorded pid is never signalled unless it is the real server; else a new server starts. Without /proc it trusts the
  file as before. Test: `TestStaleSessionPointingAtAnotherListenerIsNotOurs`.
- **AS-2 launch code.** A browser (xdg-open argv, printed address, history) now only sees
  `http://127.0.0.1:<port>/#c=<code>[&go=/route]`: 128 random bits, valid 60 s (`localui.LaunchTTL`), single use. The page
  strips the fragment first, then `POST /local-api/exchange {code}` (the only `/local-api` route without a bearer token;
  same-origin `Origin` required, JSON, `Sec-Fetch-Site` same-origin) returns the session token, kept in `sessionStorage`.
  `POST /local-api/launch` (bearer token) mints a code; `foxsync gui`, the tray and the Share-key entries call
  `localui.LaunchURL`, which asks the running server (never falling back to a token address). `foxsync ui` prints a code
  address once. The token itself stays in the 0600 `ui-session.json` for the owner's own tools. The old `#t=` address is no
  longer accepted by the page. A reload keeps working (token in `sessionStorage`); a second tab or a re-used address says
  the link was used up (401 `bad_code`). Playwright suites mint a code per navigation (`ui/tests/launch.mjs`) from the
  session address that the e2e scripts read from `ui-session.json` (`session_url` in `e2e-lib.sh`). The earlier
  `#t=<token>&go=` text in sections 19 and 26 is superseded by this section.

