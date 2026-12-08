package daemon

import (
	"encoding/binary"
	"strings"
	"unicode/utf16"
)

// isWatchedName: the files whose creation, removal or change means a browser started or stopped using a profile
// (or changed its version): the lock files and compatibility.ini. Names compare case-insensitively on Windows
// file systems, which is harmless on Linux because no other file differs only by case.
func isWatchedName(name string) bool {
	switch strings.ToLower(name) {
	case "lock", ".parentlock", "parent.lock", "compatibility.ini":
		return true
	}
	return false
}

// parseNotifyBuffer returns the file names in a ReadDirectoryChangesW result buffer: a chain of
// FILE_NOTIFY_INFORMATION records {NextEntryOffset, Action, FileNameLength (bytes), FileName (UTF-16)}.
// OS-neutral so it is tested on Linux.
func parseNotifyBuffer(buf []byte) []string {
	var names []string
	off := 0
	for off+12 <= len(buf) {
		next := int(binary.LittleEndian.Uint32(buf[off:]))
		nlen := int(binary.LittleEndian.Uint32(buf[off+8:]))
		start := off + 12
		if nlen < 0 || start+nlen > len(buf) {
			break
		}
		u := make([]uint16, nlen/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(buf[start+2*i:])
		}
		names = append(names, string(utf16.Decode(u)))
		if next == 0 {
			break
		}
		off += next
	}
	return names
}
