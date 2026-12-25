package service

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"foxsync/internal/fsutil"
	"foxsync/internal/paths"
	"foxsync/internal/platform"
)

// Task is the Windows method (DESIGN section 52): a Task Scheduler task that starts `foxsync daemon` when the
// user logs on. It is registered for the current user only and runs with that user's normal rights, so it needs no
// administrator. The task definition is XML (the only way to set restart and battery behaviour) given to
// schtasks.exe; the XML text that was registered is kept in the data dir, so a moved program is noticed. Task names are
// shared by the whole computer, so each account's task carries its SID (section 52.9).
const Task = "task"

// legacyTaskName is the one name every account used before; only a task of this account is ever touched. Replaced in tests.
var legacyTaskName = "foxsync"

// currentSID is replaced in tests.
var currentSID = platform.CurrentUserSID

// TaskName is the name of this account's task.
func TaskName() string {
	id := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`\/:*?"<>|`, r) || r < ' ' {
			return '-'
		}
		return r
	}, taskUser())
	if id == "" {
		id = "user"
	}
	return legacyTaskName + "-" + id
}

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

// taskUser is the account the task runs as: the SID of the current token (right for domain, Microsoft and renamed
// accounts alike, where DOMAIN\name from the environment can be wrong), else DOMAIN\name.
func taskUser() string {
	if sid := currentSID(); sid != "" {
		return sid
	}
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

// registerTask registers the task with schtasks from a temporary XML file and only then writes the marker: a failed
// registration leaves no marker behind, so nothing believes a task exists that was never created (and the next
// Ensure tries again). Under FOXSYNC_HOME the real Task Scheduler is never touched; the marker is written alone.
func registerTask(env paths.Env, exe string) error {
	xml := utf16LE(TaskXML(platform.BackgroundExe(exe), taskUser())) // the window-less program on Windows
	if err := fsutil.MkdirPrivate(env.DataDir); err != nil {
		return err
	}
	if realSystem() {
		tmp := taskMarkerPath(env) + "." + strconv.Itoa(os.Getpid()) + ".new" // the daemon and a command may register at once
		if err := fsutil.WriteFileAtomic(tmp, xml, 0o600); err != nil {
			return err
		}
		defer os.Remove(tmp)
		if out, err := schtasks("/Create", "/TN", TaskName(), "/XML", tmp, "/F"); err != nil {
			return fmt.Errorf("schtasks /Create: %v: %s", err, strings.TrimSpace(string(out)))
		}
	}
	return fsutil.WriteFileAtomic(taskMarkerPath(env), xml, 0o600)
}

// queryTask reads a task's definition. It changes nothing.
func queryTask(name string) (string, error) {
	out, err := schtasks("/Query", "/TN", name, "/XML")
	return strings.ReplaceAll(string(out), "\x00", ""), err // UTF-16 comes through as ASCII with NULs
}

var (
	principalUser = regexp.MustCompile(`(?s)<Principals>.*?<UserId>(.*?)</UserId>`)
	taskDisabled  = regexp.MustCompile(`(?s)<Settings>.*<Enabled>\s*false\s*</Enabled>.*</Settings>`)
)

// ownTask says whether a task definition runs as this account. Any doubt says no.
func ownTask(xml string) bool {
	m := principalUser.FindStringSubmatch(xml)
	if m == nil {
		return false
	}
	who := strings.TrimSpace(m[1])
	if sid := currentSID(); sid != "" && strings.EqualFold(who, sid) {
		return true
	}
	d, n := os.Getenv("USERDOMAIN"), os.Getenv("USERNAME")
	return d != "" && n != "" && strings.EqualFold(who, xmlEscape(d+`\`+n))
}

// legacyTask returns the task "foxsync" when there is one and it is this account's.
func legacyTask() (string, bool) {
	if goos != "windows" || !realSystem() {
		return "", false
	}
	xml, err := queryTask(legacyTaskName)
	if err != nil || !ownTask(xml) {
		return "", false
	}
	return xml, true
}

// QueryTask reads the definition of the task that starts this account's background sync: its own, or the old one
// while that has not been moved yet. It changes nothing.
func QueryTask() (string, error) {
	xml, err := queryTask(TaskName())
	if err != nil {
		if old, ok := legacyTask(); ok {
			return old, nil
		}
	}
	return xml, err
}

// removeLegacyTask deletes the old task, but only once this account's own task is there. Deleting a task does not end
// the program it started, so the background sync may do this from inside the old task.
func removeLegacyTask() error {
	if _, ok := legacyTask(); !ok {
		return nil
	}
	if xml, err := queryTask(TaskName()); err != nil || !ownTask(xml) {
		return fmt.Errorf("the scheduled task %s cannot be confirmed; the old task %s stays", TaskName(), legacyTaskName)
	}
	out, err := schtasks("/Delete", "/TN", legacyTaskName, "/F")
	return wrapOut(err, out)
}

// MoveTask gives an installed task its per-account name: it registers this account's task when that is missing (also
// after another account took the shared name), then removes the old one if it is ours. It never starts or ends
// anything, and a step that fails leaves the old task as it was. Without an installed task it does nothing.
func MoveTask(env paths.Env, exe string) (bool, error) {
	if goos != "windows" || !realSystem() || !fileExists(taskMarkerPath(env)) {
		return false, nil
	}
	old, haveOld := legacyTask()
	_, err := queryTask(TaskName())
	missing := err != nil
	if missing {
		if err := checkExe(exe); err != nil {
			return false, err
		}
		if err := registerTask(env, exe); err != nil {
			return false, err
		}
		xml, err := queryTask(TaskName())
		if err != nil || !ownTask(xml) {
			return false, fmt.Errorf("the scheduled task %s was registered but cannot be confirmed", TaskName())
		}
		// switched off by the user: the new one is too
		if haveOld && taskDisabled.MatchString(old) {
			if out, err := schtasks("/Change", "/TN", TaskName(), "/DISABLE"); err != nil {
				_, _ = schtasks("/Delete", "/TN", TaskName(), "/F")
				return false, wrapOut(err, out)
			}
		}
	}
	if haveOld {
		if err := removeLegacyTask(); err != nil {
			return false, err
		}
	}
	return missing || haveOld, nil
}

// RefreshTask moves the task to its per-account name and re-registers it when the program moved since it was
// registered. It never starts anything.
func RefreshTask(env paths.Env, exe string) (bool, error) {
	moved, err := MoveTask(env, exe)
	if err != nil {
		return false, err
	}
	cur, err := os.ReadFile(taskMarkerPath(env))
	if err != nil || string(cur) == string(utf16LE(TaskXML(platform.BackgroundExe(exe), taskUser()))) {
		return moved, nil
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
			_, _ = schtasks("/Delete", "/TN", TaskName(), "/F")
			if _, ok := legacyTask(); ok {
				_, _ = schtasks("/Delete", "/TN", legacyTaskName, "/F")
			}
		}
		if err := os.Remove(p); err != nil {
			return nil, err
		}
	}
	return []string{"removed the scheduled task " + TaskName()}, nil
}

// startTask asks Task Scheduler to run the task now.
func startTask() error {
	out, err := schtasks("/Run", "/TN", TaskName())
	if err != nil {
		if _, ok := legacyTask(); ok { // not moved yet
			out, err = schtasks("/Run", "/TN", legacyTaskName)
		}
	}
	return wrapOut(err, out)
}
