## 90. Notifications on Windows

Until 0.12 a notification on Windows was a toast shown by a hidden Windows PowerShell: slow to start and labelled
"Windows PowerShell". `notify.Send` now calls `Shell_NotifyIconW` (shell32) itself, through `golang.org/x/sys/windows`.
Windows 10 and 11 show such a balloon as a normal notification.

- Each notification has its own hidden window and a temporary icon in the notification area (foxsync's icon, tip
  "foxsync"), all on one locked thread. It does not borrow the tray's icon: the tray library keeps its window to
  itself, and `Send` must also work in a process without a tray. So a second foxsync icon is there while it shows.
- `Send` returns when Windows has taken the notification. The icon is removed when Windows reports a timeout or a click,
  and after 30 s at the latest (longer if the caller asks): removing it earlier takes the notification with it.
- The name Windows shows above the notification is the program's file description, so both exes carry a version
  resource saying "foxsync" (`cmd/foxsync/rsrc_windows_amd64.syso`, written by `go generate ./cmd/foxsync`).
- A notification ends with its process. The tray calls `notify.Settle` (up to 5 s) before it restarts after an update.
- Title and text are cut to 63 and 255 UTF-16 units, on a whole character, with an ellipsis.
- Without a taskbar (service, SSH login) `Send` returns an error at once.

Tests: `notify/balloon_test.go` (cutting, structure layout: 976 bytes on amd64), `notify/notify_windows_test.go`.
Whether a notification looks right is for a person at a Windows desktop.
