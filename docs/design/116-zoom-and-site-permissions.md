## 116. Zoom and site permissions of Chrome-family profiles

Zoom (the default level and per site) and the allow and block decisions per site travel in the shared layer, so between
all Chrome-family browsers of a synced profile. Code: `agent/internal/snapshot/sites.go`. Linux only, where the format
was measured.

### What travels

One item per thing, `foxsync.site.…`, merged like any setting (different sites combine; the same one changed on both
sides: the newest wins) and written into `Preferences` only by this code, with the browser closed and after the usual
backup.

- Zoom: `partition.default_zoom_level.x` and `partition.per_host_zoom_levels.x.<host>`. Other partitions (apps) stay.
- Permissions: `profile.content_settings.exceptions.<kind>.<pattern>` for notifications, camera, microphone, location,
  pop-ups, sound, JavaScript, cookies, images and automatic downloads: allow or block, for cookies also "until the
  browser closes". The pattern is a web address.
- Not: a grant for a while or for a session, "ask", a pattern of an extension, a browser page or a file path, anything
  of a device (USB, serial, HID, Bluetooth), lists the browser keeps itself (engagement, blocking after dismissals,
  vendor defaults), last-used times. Incognito is never in `Preferences`.
- "Allow" for camera, microphone and location travels too: Firefox profiles sync those in `permissions.sqlite` like any
  other permission (section 73), so the same is done here. Unlike there, they reach the other browsers of the family.

A decision or zoom level removed on one computer is removed on the others, like a setting. Joining with "adopt" takes
the synced profile's and drops this profile's own. A section the writing computer could not read (unknown shape, another
system, an older foxsync) is carried on unchanged and removes nothing; an entry of an unknown shape is never rewritten.

### Measured

Chromium 156, Chrome 159, Edge 159, Brave 1.101, Vivaldi 8.3, Opera and Opera GX 142, a fresh profile with the items
written as above, then asked in the browser:

- notifications, camera, microphone, location: granted on the allowed site, denied on the blocked one, all seven;
  pop-ups and cookies allowed and blocked, JavaScript and images blocked, all seven. Sound and automatic downloads were
  only seen to be kept after a run (all seven).
- Default zoom applies in all seven. Zoom per site applies in all but Vivaldi, which zooms in its own way and ignores it
  (the entry stays).
- Format as written by the browsers themselves: the same in six; Edge's settings page was not driven by the script, so
  its own writing was not seen, only that it obeys.
