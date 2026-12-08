package service

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"foxsync/internal/fsutil"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
)

// Task is the Windows method (DESIGN section 52): a Task Scheduler task that starts `foxsync daemon` when the
// user logs on. It is registered for the current user only and runs with that user's normal rights, so it needs no
// administrator. The task definition is XML (the only way to set restart and battery behaviour) given to
// schtasks.exe; the XML text that was registered is kept in the data dir, so a moved program is noticed.
const (
	Task     = "task"
	taskName = "foxsync"
)

func taskMarkerPath(env paths.Env) string { return filepath.Join(env.DataDir, "task.xml") }

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;").Replace(s)
}

// TaskXML is the task definition. user is DOMAIN\name (or just name). OS-neutral so it is tested on Linux.
func TaskXML(exe, user string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>foxsync profile sync agent</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>%[2]s</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>%[2]s</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>false</Hidden>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>999</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%[1]s</Command>
      <Arguments>daemon</Arguments>
    </Exec>
  </Actions>
</Task>
`, xmlEscape(exe), xmlEscape(user))
}

// utf16LE encodes s with a byte order mark: the encoding schtasks /XML reads reliably.
func utf16LE(s string) []byte {
	u := utf16.Encode([]rune(strings.ReplaceAll(s, "\n", "\r\n")))
	b := make([]byte, 2+2*len(u))
	b[0], b[1] = 0xFF, 0xFE
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2+2*i:], c)
	}
	return b
}

// taskUser is the account the task runs as.
func taskUser() string {
	name := os.Getenv("USERNAME")
	if name == "" {
		name = os.Getenv("USER")
	}
	if d := os.Getenv("USERDOMAIN"); d != "" && name != "" {
		return d + `\` + name
	}
	return name
}

// schtasks runs schtasks.exe (replaced in tests).
var schtasks = func(args ...string) ([]byte, error) { return run("schtasks", args...) }

// registerTask writes the XML next to the marker and registers it (replacing an existing task of the same name).
func registerTask(env paths.Env, exe string) error {
	xml := TaskXML(platform.BackgroundExe(exe), taskUser()) // the window-less copy on Windows
	if err := fsutil.MkdirPrivate(env.DataDir); err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(taskMarkerPath(env), utf16LE(xml), 0o600); err != nil {
		return err
	}
	if !realSystem() {
		return nil // FOXSYNC_HOME: the definition is written, the real Task Scheduler is never touched
	}
	if out, err := schtasks("/Create", "/TN", taskName, "/XML", taskMarkerPath(env), "/F"); err != nil {
		return fmt.Errorf("schtasks /Create: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// RefreshTask re-registers the task when the program moved since it was registered. It never starts anything.
func RefreshTask(env paths.Env, exe string) (bool, error) {
	cur, err := os.ReadFile(taskMarkerPath(env))
	if err != nil || string(cur) == string(utf16LE(TaskXML(platform.BackgroundExe(exe), taskUser()))) {
		return false, nil
	}
	if err := checkExe(exe); err != nil {
		return false, err
	}
	return true, registerTask(env, exe)
}

// removeTask deletes the task and its marker; it reports what it did.
func removeTask(env paths.Env, dry bool) ([]string, error) {
	p := taskMarkerPath(env)
	if !fileExists(p) {
		return nil, nil
	}
	if !dry {
		if realSystem() {
			_, _ = schtasks("/Delete", "/TN", taskName, "/F")
		}
		if err := os.Remove(p); err != nil {
			return nil, err
		}
	}
	return []string{"removed the scheduled task " + taskName}, nil
}

// startTask asks Task Scheduler to run the task now.
func startTask() error {
	out, err := schtasks("/Run", "/TN", taskName)
	return wrapOut(err, out)
}
