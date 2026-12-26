//go:build windows

package platform

import "golang.org/x/sys/windows"

// CurrentUserSID is the security identifier (S-1-5-21-...) of the user this process runs as, "" when it cannot be read.
func CurrentUserSID() string {
	tok := windows.GetCurrentProcessToken()
	u, err := tok.GetTokenUser()
	if err != nil || u.User.Sid == nil {
		return ""
	}
	return u.User.Sid.String()
}
