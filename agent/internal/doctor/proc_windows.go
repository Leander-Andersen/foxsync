package doctor

import (
	"errors"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// listFoxsync lists this user's foxsync processes. It only reads.
func listFoxsync() ([]Proc, error) {
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		return nil, err
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	var out []Proc
	pe := windows.ProcessEntry32{}
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		name := windows.UTF16ToString(pe.ExeFile[:])
		if !isFoxsyncImage(name) {
			continue
		}
		p, mine, ok := inspect(pe.ProcessID, me.User.Sid)
		switch {
		case ok && mine:
			out = append(out, p)
		case !ok:
			// another user's session is another user's business; in this one it may be ours
			var s uint32
			if windows.ProcessIdToSessionId(pe.ProcessID, &s) != nil || s == session {
				out = append(out, Proc{PID: int(pe.ProcessID), Image: name, Unsure: true})
			}
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return out, nil
}

func inspect(pid uint32, me *windows.SID) (p Proc, mine, ok bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return p, false, false
	}
	defer windows.CloseHandle(h)
	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return p, false, false
	}
	defer tok.Close()
	u, err := tok.GetTokenUser()
	if err != nil {
		return p, false, false
	}
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return p, false, false
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return p, false, false
	}
	return Proc{PID: int(pid), Image: windows.UTF16ToString(buf[:n]), Started: time.Unix(0, created.Nanoseconds())}, u.User.Sid.Equals(me), true
}
