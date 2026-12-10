//go:build windows

package platform

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iphlpapi                = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = iphlpapi.NewProc("GetExtendedTcpTable")
)

const (
	afInet                   = 2
	tcpTableOwnerPidListener = 3
)

// ListenerPIDs returns the pids of the processes listening on 127.0.0.1:port (IPv4), from the TCP table.
func ListenerPIDs(port int) ([]int, error) {
	size := uint32(8192)
	for try := 0; try < 5; try++ {
		buf := make([]byte, size)
		r, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, afInet, tcpTableOwnerPidListener, 0)
		switch r {
		case 0:
			return ParseTCPListenerTable(buf, port), nil
		case uintptr(windows.ERROR_INSUFFICIENT_BUFFER):
			continue // size now holds what is needed
		default:
			return nil, errors.New("GetExtendedTcpTable failed")
		}
	}
	return nil, errors.New("GetExtendedTcpTable: the table kept growing")
}

// ProcessUserSID is the security identifier of the user a process runs as ("" when it cannot be read).
func ProcessUserSID(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return ""
	}
	defer tok.Close()
	u, err := tok.GetTokenUser()
	if err != nil || u.User.Sid == nil {
		return ""
	}
	return u.User.Sid.String()
}
