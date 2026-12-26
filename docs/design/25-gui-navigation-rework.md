## 25. GUI navigation rework (0.7.0)

Owner feedback: "I totally didn't realize I had to click that small text link on the profile; you should be able to
just press on the profile." Listed items were only reachable through a small text link in their first cell. The GUI
(`ui/`, used as the local GUI and the web app) now treats every listed item as one big click target.

**Whole-row / whole-card click targets (stretched link).** The item's name stays a real `<a href="#/...">` (so Enter,
middle-click, "open in new tab", screen readers and the existing `getByRole("link")` selectors keep working). CSS
(`.clickable` + `a.stretch::after { position:absolute; inset:0 }`) stretches that link over the whole card or table
row. Buttons, inputs and other links inside the row get `position:relative; z-index:1`, so they sit above the cover:
a click on "Link…", "Delete…" or "Revoke…" does what the button says and never navigates (no `stopPropagation`
needed, and no JS handler that could miss a keyboard path). Affordances: pointer cursor, border / row background on
hover, a chevron that turns accent-coloured, and a focus ring drawn on the whole card or row
(`:has(a.stretch:focus-visible)`), not only around the name. On narrow screens the stacked rows keep the chevron at the
top right and stay fully tappable.

Where it applies (the overview cards until 0.13.0, section 94): Overview profile cards; "This computer" local profile rows; Devices rows; Admin account rows;
Conflicts rows in the web app; the profile header of each Conflicts group in the local app (the group body holds
checkboxes and diffs, so only the header is the target); the profile rows on a device's page.

**Pages behind the rows.**
- Linked local profile -> the synced profile's page (`#/profile/<id>`). Unlinked local profile -> new local profile page
  `#/local/<url-encoded folder>`: browser, folder, profile list root, profile group, state pills, linked-to, last
  version, and the actions as visible buttons (Link…, Unlink…, Re-register, Delete…, "Open the synced profile").
  "Add to Firefox/Waterfox" and "Copy into a new profile" act on a synced profile, so they live on the synced
  profile's page; the local page says so for an unlinked profile instead of showing dead buttons.
  The dialogs are the existing ones (the delete dialog is reused unchanged).
- Device -> new device page `#/devices/<id>`: added / last seen / last synced, key state (missing keys, pointing at
  Share key on Devices), the profiles the device reports (rows that open the profile), and Revoke… in the web app.
  The revoke dialog moved to an exported `RevokeDialog` shared by the list and the page.

**Headers and back navigation.** `PageHead` takes `crumbs` and renders a breadcrumb (`nav[aria-label=Breadcrumb]`,
`data-testid="crumbs"`): "Overview / <profile>", "This computer / <profile>", "Devices / <device>",
"Admin / Accounts / <account>", "Devices / Approve a device". Everything is a hash route and `hashchange` drives the
view, so the browser's back and forward buttons work; the old "<- All profiles" text links were replaced.

**Actions stay visible controls.** The synced profile page keeps Sync now (primary), Add to / Open in Firefox and
Waterfox, Link a local profile…, Copy into a new profile… and Unlink… as plain buttons in the "On this computer"
card, directly under the header. Nothing is only reachable by keyboard or hidden in a menu (a "More" menu was
considered and not needed: there are five buttons).

**Tests.** `ui/tests/nav.mjs` (run by `agent/scripts/e2e-guimanage.sh` after `manage.mjs`): click on a non-link spot of
a card / row, keyboard (Tab, focus ring on the whole item, Enter), nested buttons not navigating, breadcrumbs, back and
forward, the unlinked-profile page, the device page, the web app's pages, and no sideways scroll at 360 px.
`ui/tests/gui.mjs` got the same row-click and 360 px checks for the web app. `e2e-gui.sh` had been failing at its seed
since 0.5.1 (device B already holds its own key copy, so `share-key` A -> B is refused); the seed now tolerates that.

