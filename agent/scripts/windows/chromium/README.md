# Trying the Chromium family on real Windows

Drivers used by hand, not part of the checks. win.py runs on the test computer (files under C:\foxsync-test\chromium13),
lin.py is the second computer (scratch Linux home beside the script), both talk to one local Worker on port 18600 that
the test computer reaches over an ssh reverse forward. The builds had ChromiumOnWindows set to true and a throwaway key.

Tried on 2026-12-28, Defender on and unchanged, no detection on the test paths:

| Browser | find, link, upload open and closed | second computer and back |
|---|---|---|
| Chrome 159 | yes | yes |
| Edge 159 | yes | yes (Edge keeps its own folder names) |
| Brave 1.101 (Chromium 159) | yes | yes |
| Vivaldi 8.3 (unpacked package) | yes | not tried |
| Opera 142, Opera GX 142 (unpacked packages) | not tried | not tried |

History is only sent once the browser is closed. Also not tried: the daemon, the page on Windows, new profiles,
several profiles of one browser. ChromiumOnWindows stays false.
