# The Chromium family on real Windows

`cdp.py` drives a Chromium-family browser over its DevTools port. The run itself is `../realchromium.py`, part of
`../realuse.py` (`--parts chromium --browsers ...`): it builds with `ChromiumOnWindows` set to true and a throwaway key.
Vivaldi, Opera and Opera GX are not installed on the test computer; their makers' packages are unpacked by hand under
`C:\foxsync-test\browsers` (`vivaldi-bin`, `opera`, `operagx`). Vivaldi runs with its window, the others headless.

Not covered: extensions and themes from a store (a person has to install one), several profiles of one browser,
sign-ins (only that the files they live in are byte for byte the same before and after). ChromiumOnWindows stays false.
