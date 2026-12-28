# 114: Repair and Remove with the Linux package

The MSI has a window with install and repair. With the .deb the same is foxsync's local page, served by the program the
package installs (the starter, 102.4). The package stays without maintainer scripts and foxsync does nothing as root.

## What a person sees

- **First start** (menu entry, or "Open" in the software centre): no foxsync of their own yet, so the starter shows the
  install page of 102, with progress, then goes on to signing in. Install is the main button and there is no Cancel; a page
  opened by a link keeps Cancel as the default.
- **Repair**: right-click the menu entry, "Repair foxsync" (`/usr/bin/foxsync repair --window`), or Settings, Check and
  repair, or `foxsync repair`. The window also offers **Remove**, the existing uninstall with its hold button. Remove
  takes the person's foxsync; the package stays and says so.
- Without a display, `repair --window` prints the same text in the terminal.

## Points

| Point | Checked | Put right |
|---|---|---|
| Settings | `config.json` can be read | never changed |
| Program | the person's program is the signed release of its own version (of the server's, when it does not start) | fetched again by the update path (signature, floor, never older than what is installed); the execute bit |
| Command | `foxsync` is found in PATH | said only |
| Menu entry | the package's entry is there; the person's link entry, icons and start of the tray | written again; the package's own entry cannot be (install the package again) |
| Background sync | start at sign-in and the running process, when signed in, not switched off and not paused | installed, started, restarted after a new program |

Each point ends as fine, fixed or not fixed. Sync state, keys, browser profiles and the enrolment are not written.
Without a network the program cannot be compared or fetched; that is said and the other points are still done.

## Choices

- `repair` on the starter is never handed to the person's copy: that may be the broken thing. `--window` sets the
  handover guard so that the page is served by the starter too. As with every starter page, a page server of the person's
  own foxsync is replaced meanwhile.
- The page of a starter may only install, repair and remove, and shows the recovery key before a removal. It neither
  starts the background sync nor writes menu entries for itself.
- Windows is unchanged: the hooks of the page are not set there, and its installer window does the repair.
- The menu action is in the package's entry only. A person without the package repairs in Settings or with
  `foxsync repair`.

## Switched off is not a fault

A background sync that the person switched off is still said everywhere (`sync_stopped` with why `switched_off`), but as a
note: yellow on the page and the website, the grey mark in the tray, a plain line in `foxsync status` and `repair`. One
that stopped by itself stays red. A server that does not know the why shows it as stopped, as before.
