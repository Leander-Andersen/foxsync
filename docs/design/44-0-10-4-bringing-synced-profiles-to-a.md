## 44. 0.10.4 bringing synced profiles to a new computer

**Symptom.** A second computer whose owner had made new, empty Firefox and Waterfox profiles could not get the synced
profiles from the GUI: the walkthrough's profile step lists only local profiles with data (empty ones are hidden), and
"Add to Firefox / Waterfox" on a synced profile's page failed with "no linked profile matches" when nothing of that
profile was linked on the computer yet. The only way was the CLI (`profile create` + `link --to`). Also, `sync User` /
`status User` reported "ambiguous" when User was linked in both browsers.

**Fix.**
- Walkthrough, profile step: "Your synced profiles" lists every synced profile of the account with a Firefox and a
  Waterfox tick box (the browsers found here; both when none is). They are ticked by default only when this computer
  has no profile with data of its own. Each tick runs the same job as "Add to <browser>": a new profile in that
  browser's root, registered (Profile Groups aware), filled from the server (common + that browser's layer when it
  exists; else common, with Places seeded from the other browser's layer) and linked. A local profile that joins a
  synced profile already brings it to its browser, so the duplicate tick is skipped.
- `CreateVariant` / `OpenProfile` (GUI "Add to …" / "Open in …", `foxsync variant create`, `foxsync open`) look the
  synced profile up on the server when nothing of it is linked here.
- A synced profile's name (or id) selects every copy linked here (`sync`, `status`, `restore`, `inspect`); local
  profile names, folder names and paths still select one copy. `use-local` needs one copy and lists the paths.
- e2e: e2e-wizard device 5 (only new, empty profiles; walkthrough brings one profile to both browsers, then "Add to
  Waterfox" on another profile's page), e2e-manage name-selector checks.

