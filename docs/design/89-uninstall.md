## 89. Uninstall

One implementation (`internal/uninstall`), three ways to it: **Uninstall foxsync** under Settings, This computer (hold
button), `foxsync uninstall` on Linux and Windows, and Windows Settings > Apps, whose Uninstall opens the same page
(`foxsync uninstall --window`, page `#/uninstall`, which also works on a computer that was never set up).

- Order: mark "removed on purpose" (nothing puts an entry back), tray (`tray.stop`), entries that start foxsync,
  background sync (`daemon.stop`, it finishes the work in hand), local page server, account, menu entries, program files,
  data. An error before the program files stops it and it can be run again; later problems are notes.
- Browser profiles are never touched. Settings, keys and linked profiles stay by default: a new install goes on.
- `--forget` / the checkbox: the computer revokes itself (`DELETE /api/devices/me`) and the data and configuration folders
  are deleted, with backups and trash. A server that cannot be reached is a note, not an obstacle. The page warns when no
  other computer has the encryption key.
- Only files with the installer's names are deleted, and only next to the running program. Under `FOXSYNC_HOME` the
  program must lie inside that home; the registry is not touched.
- Windows cannot delete the file of a running program. It is moved to the user's folder for temporary files, which
  Windows cleans up. No helper process and no script.
- The Apps entry is in HKCU (no administrator) and is written by `install-desktop` and by the tray and the local page
  when it is missing or shows another version, so computers that only update get it too.
- The local page server stays until the page has shown the result (at most a minute), answers everything else with 410
  and removes what it kept open when it ends.

Tests: `uninstall_test.go`, `userpath_test.go`, `ui/tests/wizard.mjs`, on real Windows `scripts/windows/update.py`.
