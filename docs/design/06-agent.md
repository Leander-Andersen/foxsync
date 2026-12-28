## 6. Agent

### 6.1 Distribution and install
- `curl -fsSL https://foxsync.example.org/install.sh | sh` — POSIX sh, no root: detects
  arch, downloads the binary to `~/.local/bin/foxsync`, verifies it, installs the
  scheduler, runs `foxsync enroll`.
- Self-update: checks `/agent/manifest.json` daily, downloads, verifies, replaces itself
  atomically, restarts the service.
- Scheduler, first that works: systemd `--user` service; user crontab `@reboot` + a
  watchdog entry; XDG autostart `.desktop`.

### 6.2 Profile discovery
Roots (each may hold `profiles.ini` / `installs.ini`):
- Firefox: `~/.mozilla/firefox`, `~/.config/mozilla/firefox` (XDG layout),
  `~/.var/app/org.mozilla.firefox/.mozilla/firefox`, `~/snap/firefox/common/.mozilla/firefox`
- Waterfox: `~/.waterfox`, `~/.var/app/net.waterfox.waterfox/.waterfox`
- Extra roots from config. The browser family is known from the root. A profile dir's
  `compatibility.ini` (`LastVersion`, `LastPlatformDir`) tells which app last opened it.

### 6.3 Running detection
A profile is "in use" if its `lock` symlink points at a live pid on this host, or
`.parentlock` is held (fcntl probe). Uses inotify, falling back to 5 s polling.

### 6.4 Cross-browser guard
If a Waterfox profile dir's `compatibility.ini` shows it was last opened by Firefox (or
the reverse), the agent flags it, restores the native files from the last snapshot of
the right browser if they were changed, and offers to create the linked variant.

