package setup

import (
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// What Windows itself answers on a full disk and when antivirus refuses a file.
func TestPlainErrorOfWindowsCodes(t *testing.T) {
	for _, code := range []error{windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL} {
		s := PlainError(&os.PathError{Op: "write", Path: "x", Err: code}, "https://a.example.org")
		if !strings.Contains(s, "free space") {
			t.Error(code, s)
		}
	}
}
