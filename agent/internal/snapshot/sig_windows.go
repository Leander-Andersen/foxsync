//go:build windows

package snapshot

import (
	"io/fs"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// lateTimes: Windows may note the new time of a file only when the program that writes it closes it. A database keeps
// its size, so while the browser runs its fingerprint proves nothing.
const lateTimes = true

// sigOf: what a directory listing says is not enough for a fingerprint here, see fileSig.
func sigOf(fs.FileInfo) (FileSig, bool) { return FileSig{}, false }

// fileSig asks the file system for the number and the times of the file at abs (fi is its lstat result). The file is
// opened without any access to its content, which disturbs nobody.
func fileSig(abs string, fi fs.FileInfo) (FileSig, bool) {
	if !fi.Mode().IsRegular() {
		return FileSig{}, false
	}
	if len(abs) >= windows.MAX_PATH-12 && filepath.IsAbs(abs) && abs[0] != '\\' {
		abs = `\\?\` + filepath.Clean(abs)
	}
	name, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return FileSig{}, false
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return FileSig{}, false
	}
	defer windows.CloseHandle(h)
	var id windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &id) != nil {
		return FileSig{}, false
	}
	// FILE_BASIC_INFO; Change is the time of the last change of any kind, which programs do not set along with the others
	var t struct {
		Created, Accessed, Written, Changed int64
		Attributes                          uint32
		_                                   uint32
	}
	if windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&t)), uint32(unsafe.Sizeof(t))) != nil {
		return FileSig{}, false
	}
	ino := uint64(id.FileIndexHigh)<<32 | uint64(id.FileIndexLow)
	if t.Changed == 0 || ino == 0 {
		return FileSig{}, false // a file system without them (FAT, some network folders)
	}
	return FileSig{Dev: uint64(id.VolumeSerialNumber), Ino: ino, Size: int64(id.FileSizeHigh)<<32 | int64(id.FileSizeLow),
		MTimeNs: t.Written * 100, CTimeNs: t.Changed * 100, Mode: uint32(fi.Mode())}, true
}

// SameMode says whether a file has the permissions a restore would give it: here only "read-only" counts.
func SameMode(sig FileSig, want fs.FileMode) bool { return fs.FileMode(sig.Mode)&0o200 == want&0o200 }
