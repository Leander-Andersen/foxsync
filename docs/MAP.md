# Where things are

Read this first; open only the design sections it names. Section 63 is the file `docs/design/63-*.md`; `docs/DESIGN.md`
is the index of all sections. It grew by release: a later section wins over an earlier one.

## One sync, from start to end (agent/internal)

1. `daemon` (`Daemon.Run`) or the CLI (`cmd/foxsync`) or the local GUI (`localui`) calls `engine.SyncProfile` (`sync.go`).
2. Is the browser open? With it closed, `snapshot.RepairExtStorage` runs first (`extorigin.go`, section 63).
3. `engine.PushProfile` (`push.go`): `snapshot.StageWith` (`stage.go`) copies what `policy.ClassifyFile`, `ClassifyPref` and
   `ClassifyExt` allow into two manifests: the common layer (all browsers) and the browser's own layer.
4. Upload: `transfer.go` (bundles, several at once) with `cdc` (chunks) and `crypt` (encryption); then a commit against the head the computer knows.
5. The head moved? `ThreeWay.Resolve` (`merger.go`) runs `merge.Merge` on base, local and remote. What has no rule
   (`merge/rules.go`, `engine/conflictrules.go`, section 50) becomes a conflict entry; `ResolveConflicts` (`uiapi.go`) settles it.
6. `engine.PullProfile` and `RestoreProfile` (`pull.go`, `restore.go`): with the browser closed, back up and
   `snapshot/apply.go` writes the files.
7. `state` keeps base, bindings and conflicts; `daemon` retries and reports.

## I want to change ...

| What | Where | DESIGN section |
|---|---|---|
| what syncs and what never does | `policy/default.json` (then `go generate ./internal/policy`), `internal/policy` | 6, 35, 61, 63, 72 |
| add-ons and their data | `snapshot/extorigin.go`, `snapshot/idbformat.go`, `snapshot/idbunit.go`, `merge/extensions.go`, `merge/samedb.go`, `policy/passwordmanagers.go` | 57, 61, 63, 77 |
| containers and their numbers | `merge/{keyed,containers,containerids}.go`, `engine/containers.go`, `snapshot/containernum.go` | 68 |
| bookmarks | `internal/places`, `merge/bookmarks.go` | 37, 59, 64 |
| conflicts, deciding and remembering | `merge/`, `snapshot/owned.go`, `engine/{conflictrules,folded,merger,uiapi}.go`, `ui/src/views/Conflicts.tsx` | 46, 50, 55-58, 73, 78 |
| finding browsers and profiles, Profile Groups | `internal/discover`, `engine/manage.go`, `engine/chromium_delete.go` | 13, 23, 27 |
| speed: transfers, cores, cache | `api/bundle.go`, `engine/{transfer,pack,heads}.go`, `snapshot/cores.go`, `worker/src/bundle.ts` | 79 |
| first sync of a computer or profile | `engine/{firsttransfer,setup,enroll}.go` | 37, 44 |
| keys, encryption, sign-in | `internal/crypt`, `engine/{keyring,keytrust,manifestauth}.go`, `worker/src/{keys,auth,enroll}.ts` | 5, 31 |
| connecting a computer: address, account, key step | `engine/{setup,account}.go`, `localui/setup.go`, `ui/src/views/Setup.tsx` | 18, 88, 91 |
| updates, channel, minimum version | `internal/release`, `worker/src/{target,agent}.ts` | 49, 56, 58, 111 |
| background sync and tray | `internal/{daemon,service,tray,desktop,notify}` | 17, 36, 52, 90 |
| uninstall | `internal/uninstall`, `desktop/install_windows.go`, `cmd/foxsync/uninstall.go`, `localui/uninstall.go`, `ui/src/views/Uninstall.tsx` | 89 |
| installers: `foxsync setup`, its window, the computer-wide starter | `internal/setup`, `internal/release/install.go`, `internal/platform/handover.go`, `cmd/foxsync/{setup,starter}.go`; `scripts/e2e-setup.sh`, `check-windows.py --setup` | 102 |
| the `foxsync://` link | `internal/link`, registration in `internal/desktop`, `localui/connect.go`, `ui/src/views/ConnectTo.tsx` | 102 |
| installers: the MSI, the .deb, downloads, pages, release | `packaging/`, `scripts/{installers.sh,check-installers.py,release.sh}`, `worker/src/setupFiles.ts`, `ui/src/{installers.ts,views/Install.tsx,views/admin/Installers.tsx}`, `cmd/foxsync/admin_installers.go`; `scripts/{e2e-installers,e2e-releasesh}.sh`, `check-windows-msi.py` | 102 |
| Repair and Remove on Linux (the .deb) | `internal/selfrepair`, `cmd/foxsync/selfrepair.go`, `ui/src/views/Computer.tsx`; `scripts/e2e-debrepair.sh` | 114 |
| installing from a terminal | `worker/src/{install,installps}.ts` | 102 |
| Windows | `internal/platform`, `*_windows.go`, `worker/src/installps.ts` | 52, 120 |
| Windows: MSI for one person, starting at sign-in, the icon | `packaging/windows/foxsync-user.wxs`, `internal/service/startup*.go`, `cmd/foxsync/{msi,visible}.go`, `ui/src/views/SignIn.tsx` | 120 |
| Chromium family | `internal/chromium`, `snapshot/chromium.go`, `policy/chromium.go` | 53 |
| which Chromium settings travel (block list, layers) | `policy/chromium_block.go`, `policy/chromium_names.txt`, `pref:` rules | 118 |
| settings map between browsers (translations, `mapped` layer) | `policy/settings_map.json`, `snapshot/mapped.go`, `scripts/settingsmap/` | 119 |
| extensions from a store that install themselves | `engine/store.go`, `snapshot/store.go`, `state/store.go` | 112 |
| zoom and site permissions (Chrome family) | `snapshot/sites.go` | 116 |
| history of other browsers | `engine/historyother.go`, `chromium/history_import.go`, `state/historyother.go` | 115 |
| recognising a computer (hardware id; `foxsync hardware` shows it) | `internal/hwid`, `engine/hardware.go`, `cmd/foxsync/hardware.go` | 99 |
| all computers for administrators, blocking | `worker/src/{hardware,devicesAdmin}.ts`, `routes/devices.ts`; `ui/src/views/admin/Device*.tsx` (also the refused ones), `deviceParts.tsx`, `SettingsKey.tsx` (making and setting SETTINGS_KEY, also on the mail page); `cmd/foxsync/admin_devices.go`; `scripts/e2e-devices.sh` | 99 |
| doctor | `internal/doctor`, `scripts/doctor.sh`, `doctor.ps1` | 60 |
| GUI (local and web are one program) | `ui/src/views`, `ui/src/backend.ts`; local API `internal/localui/handlers.go` | 25, 62 |
| the overview: profile cards and their states | `ui/src/views/Overview.tsx`, `ui/src/derive.ts`, `ui/src/styles/overview.css` | 94 |
| server routes | `worker/src/index.ts`, administration in `worker/src/routes/*.ts`; `do.ts` holds each profile's head | 8, 14 |
| administration (server, CLI) | `worker/src/{accountsAdmin,signups,admins,devicesAdmin,audit,auditActions}.ts`; `cmd/foxsync/admin*.go` | 14, 96 |
| lists, stored secrets, background jobs (0.13) | `worker/src/{paging,secretbox,jobs}.ts` | |
| backup groups: which versions of which profile are kept | `worker/src/{retentionSettings,backupGroups,waiting,prune}.ts`, `cmd/foxsync/admin_backup.go` | 97 |
| deleting an account completely; a new table needs its line in `TABLES` | `worker/src/accountDelete.ts`, `routes/deletion.ts` | 95 |
| invitations, the Cloudflare login list, reading a file of people | `worker/src/{invites,inviteMail,inviteState,accessList,listConnection,listApi}.ts`, `ui/src/csv.ts`, `ui/src/views/admin/{Invites,InviteFile,ListConnect}.tsx`; `e2e-invites.sh`, `e2e-connect.sh` | 100 |
| mail settings, SMTP client, smtp2go API, mail queue | `worker/src/{mail,smtp,smtpSocket,mailApi,mailQueue}.ts`, `routes/mail.ts`; page `ui/src/views/admin/Mail.tsx`; `e2e-mail.sh` | 98 |
| storage limits, retention, cleanup | `worker/src/{quota,retention,gc,prune,fold}.ts` | 32-34 |
| storage pages (bar per account, profile, group), "Clean up now" | `worker/src/{prune,retention,retentionAdmin}.ts`, `ui/src/views/admin/{Storage,StorageBar}.tsx`, `cmd/foxsync/admin_backup.go` | 110 |
| removing deleted profiles, start over with a new key | `worker/src/{purge,startover}.ts`, `ui/src/views/{RemoveDeleted,NewKey}.tsx` | 93 |
| diagnostics (optional module) | `internal/diag`, `worker/src/diag`, `routes/diag.ts`, `ui/src/views/Diagnostics.tsx`, `views/admin/Diagnostics.tsx` | 101 |
| health, Repair, how a computer stands | `internal/health`, `worker/src/health.ts`, `ui/src/health.ts`, `views/health.tsx` | 106 |
| a release for Linux only (no Windows programs) | `worker/src/{target,agent,setupFiles}.ts`, `release.sh --linux-only`, `ui/src/linuxonly.tsx`; `scripts/e2e-linuxonly.sh` | 107 |
| privacy notice, "I have read it", download of own data; a new table needs a row | `worker/src/{privacy,privacyData}.ts`, `routes/privacy.ts`, `ui/src/views/privacy.tsx`, `internal/{api,localui}/privacy.go`, `cmd/foxsync/privacy.go`; `scripts/e2e-privacy.sh` | 113 |
| time limits (audit 12 months, removed computers 90 days), deleting one's own account | `worker/src/{retire,accountDelete,deleteCode}.ts`, `routes/deletion.ts`, `ui/src/views/privacy.tsx`; `test/workers/limits.test.ts` | 117 |
| what the server costs: counting per account, the price table, Admin > Costs | `worker/src/{meter,prices,costs}.ts`, `routes/costs.ts`, `ui/src/views/admin/Costs.tsx`, `cmd/foxsync/admin_costs.go`; `scripts/{e2e-costs.sh,check-costs.py}`; a new binding must be wrapped in `meter.ts` | 121 |
| Report a problem: what a computer collects and cleans, sending, the administrator's list | `internal/report`, `internal/localui/report.go`, `cmd/foxsync/{report,admin_reports}.go`; `worker/src/{reports,reportsPrune}.ts`; `ui/src/{reportOpen,reportApi}.ts`, `views/{Report,MyReports}.tsx`, `views/admin/Reports.tsx`; `scripts/e2e-report.sh` | 122 |
| database | `worker/migrations` (applied by the Worker itself) | 15 |

## Checks

`python3 -I agent/scripts/check.py` runs everything quick in about a minute (`--help` for more). Scenarios are
`agent/scripts/e2e-*.sh`; random histories `engine/fuzz_conflict_test.go`; real Firefox `scripts/e2e-addonstorage.sh` and
`scripts/soak.sh`. A new kind of synced file counts as working when a real browser has used it after a sync.
On a real Windows computer: `scripts/check-windows.py` (section 71).
