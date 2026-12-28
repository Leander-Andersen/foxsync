# 112. Extensions from a store install themselves

Chrome-family profiles, Linux only (Windows uses the registry for this and stays off; macOS not measured). On by
default, with a switch per profile. foxsync asks no question of its own and bypasses none of the browser's.

## What travels

Only the ids, with their kind and name, as settings `foxsync.store.<id>` of the shared layer: encrypted like the rest, so the server
sees none, and merged one by one. They are no setting of any browser and are never written into `Preferences`.
Collected from `Preferences` `extensions.settings` (read only): installed by the person or by such a file, from the
Chrome Web Store (`from_webstore`) or from Edge's own store (its update address); not what came with the browser, a
policy or a folder. Of the themes only the one in use. Extension files and data are never read.

## The list across computers

A computer announces an id when it appears there and was not received from another one. It takes an id out of the list
when the person removes it there (also one that was received but never announced). Nothing is removed anywhere else;
the id is only no longer offered to computers that lack it. `state/store.go` keeps per linked profile what was there at
the last successful push and what was received.

A version of foxsync from before this drops the ids from the shared layer when it pushes; they come back only when the
extension is installed again.

## What is written

`<browser data folder>/External Extensions/<id>.json` with the store's update address, only when no file of that name
is there. foxsync never changes or removes one, also not on unlink or uninstall (the uninstall says that the
extensions stay). Ids are checked (32 letters a to p) before they become a file name.

Nothing is written, and the page and `foxsync extensions` list the item with its store link and the reason, when:

- the browser has a second profile that does not sync the same synced profile (the file reaches all of them);
- the browser is Opera or Opera GX;
- it is a theme, unless the rule below allows it;
- it is from Edge's store and the browser is not Edge;
- the switch is off.

**Themes** install themselves only in Chromium and Brave, only into a profile with no theme or colour of its own, and
only once per linked profile: a different theme chosen later elsewhere is listed, not installed.

A second profile added later: nothing new is written, the files stay, the page says that the browser gives them to all
its profiles.

A state is only claimed from what is in the profile: installed, waiting for the browser's next start, or to be
installed by hand (also after a start that installed nothing).

## Measured

Chromium 156, Chrome 159, Edge 159, Brave 1.101, Vivaldi 8.3, Opera and Opera GX 142; the vendors' own packages.

| | Chromium | Chrome | Edge | Brave | Vivaldi | Opera, GX |
|---|---|---|---|---|---|---|
| file installs a Web Store extension | yes | not reliably | yes | yes | yes | ignored |
| enabled without a question | yes | when it did | yes | yes | yes | - |
| also into a second profile | yes | when it did | yes | yes | yes | - |
| removing the file removes it | yes | not measured | yes | yes | yes | - |
| person removes it, file stays: it stays away | yes | not measured | yes | yes | yes | - |

- Chrome installed in the first run of design 108 and in none of the later ones (headless and with a window, several
  starts). Its log shows the update request being made and no error. Unexplained, hence the fallback.
- A theme that arrives this way becomes the one in use and the browser then treats the earlier one as removed
  (Chromium, with a window). So themes are listed only.
- Edge installs an id of its own store when the file names Edge's address.
- Going back to the default with the real button (Chromium, Brave): the theme is switched off, at the next start
  removed and remembered as removed; it does not return while the file stays. Not measured in Edge (the button was
  not found), Chrome (installs nothing) or Vivaldi (its own themes): list only there.
- The removal by the person was made with a real window and the browser's own dialog.

## Names and the start that did not install

- The name travels with the id, inside the encrypted data: the browser's own `Preferences` hold the manifest with its
  messages already put in (measured in Chrome, Edge, Chromium, Brave and Vivaldi; the file on disk says
  `__MSG_…`), so no extension file is read. Control and direction characters are removed, 100 characters at most; a
  placeholder is no name. The page and the command line show "Unknown extension" then, and the id is in the link's
  tooltip and address. A name once listed stays.
- "The browser was started and did not install it" needs a session start (`sessions.event_log`, type 0, seen in all
  seven) after the file was written, with the browser closed again. A browser that was open at the writing also writes
  its files while closing.
