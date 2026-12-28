package service

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"foxsync/internal/paths"
	"foxsync/internal/platform"
)

// Task is how older Windows installs start (DESIGN sections 52 and 120): a Task Scheduler task of this user. foxsync
// makes none any more. An existing one is run as it is, and removed when the person asks for something else (the
// sign-in switch, Repair, uninstall). The definition that was registered was kept in the data dir: the sign that there is
// one. Task names are shared by the whole computer, so each account's task carries its SID (section 52.9).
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

// queryTask reads a task's definition. It changes nothing.
func queryTask(name string) (string, error) {
	out, err := schtasks("/Query", "/TN", name, "/XML")
	return strings.ReplaceAll(string(out), "\x00", ""), err // UTF-16 comes through as ASCII with NULs
}

var (
	principalUser = regexp.MustCompile(`(?s)<Principals>.*?<UserId>(.*?)</UserId>`)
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

// ErrTaskTaken: this account has no task because another account's install took over the shared name.
var ErrTaskTaken = errors.New("the shared scheduled task belongs to another account")

// QueryTask reads the definition of the task that starts this account's background sync: its own, or the old shared
// name while `foxsync install-service` has not been run since. It changes nothing.
func QueryTask() (string, error) {
	xml, err := queryTask(TaskName())
	if err != nil {
		if old, ok := legacyTask(); ok {
			return old, nil
		}
		if goos == "windows" && realSystem() {
			if other, oerr := queryTask(legacyTaskName); oerr == nil && !ownTask(other) {
				return "", ErrTaskTaken
			}
		}
	}
	return xml, err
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
		if _, ok := legacyTask(); ok { // still under the old name
			out, err = schtasks("/Run", "/TN", legacyTaskName)
		}
	}
	return wrapOut(err, out)
}
