package notify

import (
	"encoding/base64"
	"unicode/utf16"
)

// powershellAppID is the application id of Windows PowerShell; a toast shown under it needs no registration.
const powershellAppID = `{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe`

// toastScriptText reads the title and body from the environment (FOXSYNC_TOAST_TITLE / FOXSYNC_TOAST_BODY), escapes
// them for XML and shows the toast. OS-neutral so the script and its encoding are checked on Linux.
const toastScriptText = `$ErrorActionPreference = 'Stop'
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
$t = [System.Security.SecurityElement]::Escape($env:FOXSYNC_TOAST_TITLE)
$b = [System.Security.SecurityElement]::Escape($env:FOXSYNC_TOAST_BODY)
$x = New-Object Windows.Data.Xml.Dom.XmlDocument
$x.LoadXml("<toast><visual><binding template='ToastGeneric'><text>$t</text><text>$b</text></binding></visual></toast>")
$n = New-Object Windows.UI.Notifications.ToastNotification $x
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('` + powershellAppID + `').Show($n)
`

// toastScript is the script as powershell.exe -EncodedCommand wants it: base64 of UTF-16LE.
func toastScript() string {
	u := utf16.Encode([]rune(toastScriptText))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	return base64.StdEncoding.EncodeToString(b)
}
