//go:build windows

package localui

import (
	"net/url"
	"strconv"

	"foxsync/internal/platform"
	"foxsync/internal/state"
)

// oursWindows is the Windows version of ours (verify.go): the listener on the session's port must be the process the
// session file names, a foxsync program, running as this user. Any step that cannot be answered says no (fail closed):
// another user's or another program's server on that port never gets the token or the opened page.
func oursWindows(sess *state.UISession) bool {
	if sess.PID <= 1 {
		return false
	}
	u, err := url.Parse(sess.URL)
	if err != nil {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 || port > 65535 {
		return false
	}
	pids, err := platform.ListenerPIDs(port)
	if err != nil || len(pids) != 1 || pids[0] != sess.PID { // exactly the named process listens there
		return false
	}
	img, err := platform.ImageName(sess.PID)
	if err != nil || !(exeLooksOurs(img) || installerMoved(img)) {
		return false
	}
	me := platform.CurrentUserSID()
	return me != "" && platform.ProcessUserSID(sess.PID) == me
}
