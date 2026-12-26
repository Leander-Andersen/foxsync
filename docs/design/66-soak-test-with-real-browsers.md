## 66. Soak test with real browsers (agent/scripts/soak.sh)

`bash agent/scripts/soak.sh [--minutes 10]` runs several worlds side by side (default: cores/3). A world is a local Worker,
an account and three computers, each with its own real Firefox profile (own add-on UUID), a test web page and a test
add-on (storage.local, IndexedDB with blobs, localStorage, OPFS, dynamic rules). Seeded random actions: open/close,
save/delete data, bookmarks, two prefs, containers, sync (browser open or closed), daemon, network cut, kill -9 during a
sync, restore, make-current, conflict resolution, settle rounds; some worlds start on b.5/b.6 and update one computer at
a time. The browser is asked after every start: can everything still save and read, is never-synced data untouched, is
anything synced lost without a listed conflict, is there a conflict without two concurrent changes; settle rounds also
check agreement, quiet uploads and `doctor`. `--seed S` replays one world (timing of daemon and kills can differ).
`--versions v0.11.0-b.6 --no-upgrade` finds the add-on UUID bug of section 63 in about a minute. Failures (FAIL ends the
world, NOTE does not; notes in `KNOWN` are listed but do not make the run red) are saved under `$FOXSYNC_SOAK_DIR/failures` with profiles, logs and `actions.log`.
Not covered: Chromium, Waterfox, history, logins/cookies, a second add-on, add-on removal/update, releases/self-update.

**Several Firefox versions.** `FOXSYNC_FIREFOX_BIN=<esr>:<new>` gives the computers of a world different versions in turn.
`agent/scripts/get-firefox.sh` downloads the newest release as Mozilla's add-on developer build (the plain release does not
load the unsigned test add-on). `check.py --release` always tests with it: people update at different times, and a new
Firefox can store data in a form an older one refuses.
