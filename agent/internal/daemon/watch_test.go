package daemon

import (
	"encoding/binary"
	"reflect"
	"testing"
	"unicode/utf16"
)

// rec builds one FILE_NOTIFY_INFORMATION record: NextEntryOffset, Action, FileNameLength (bytes), FileName (UTF-16).
func rec(name string, last bool) []byte {
	u := utf16.Encode([]rune(name))
	n := 12 + 2*len(u)
	pad := (4 - n%4) % 4
	b := make([]byte, n+pad)
	if !last {
		binary.LittleEndian.PutUint32(b[0:], uint32(n+pad))
	}
	binary.LittleEndian.PutUint32(b[4:], 1)
	binary.LittleEndian.PutUint32(b[8:], uint32(2*len(u)))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[12+2*i:], c)
	}
	return b
}

func TestParseNotifyBuffer(t *testing.T) {
	buf := append(append(rec("parent.lock", false), rec("prefs.js", false)...), rec("Profile ä", true)...)
	got := parseNotifyBuffer(buf)
	want := []string{"parent.lock", "prefs.js", "Profile ä"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
	if got := parseNotifyBuffer(nil); len(got) != 0 {
		t.Fatal(got)
	}
	// a record that claims more name bytes than the buffer holds must not panic or read past the end
	bad := rec("parent.lock", true)
	binary.LittleEndian.PutUint32(bad[8:], 4000)
	if got := parseNotifyBuffer(bad); len(got) != 0 {
		t.Fatalf("truncated record: %q", got)
	}
}

func TestIsWatchedName(t *testing.T) {
	for _, n := range []string{"lock", ".parentlock", "parent.lock", "PARENT.LOCK", "compatibility.ini"} {
		if !isWatchedName(n) {
			t.Errorf("%q should wake the daemon", n)
		}
	}
	for _, n := range []string{"prefs.js", "places.sqlite", "lock.txt"} {
		if isWatchedName(n) {
			t.Errorf("%q should not wake the daemon", n)
		}
	}
}
