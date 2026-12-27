package diag

import (
	"context"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"foxsync/internal/api"
)

// Another program holding a file of the module open (a virus scanner) costs a sync a moment, not two seconds.
func TestHeldFileCostsLittle(t *testing.T) {
	r, _ := rec(t)
	r.Choose(context.Background(), &fake{state: api.DiagState{ServerOn: true}}, true)
	r.Record(obs)
	p, err := windows.UTF16PtrFromString(r.path("queue.json"))
	if err != nil {
		t.Fatal(err)
	}
	// shared for reading and writing, not for deleting: the file cannot be replaced
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	s := time.Now()
	r.Record(obs)
	if d := time.Since(s); d > time.Second {
		t.Errorf("a held file costs %v", d)
	} else {
		t.Logf("a held file costs %v", d)
	}
}
