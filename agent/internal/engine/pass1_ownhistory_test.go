package engine

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"foxsync/internal/crypt"
)

// A second profile of the same computer (same device id) joins a profile only this computer wrote with the "merge" first
// transfer. The head is made only of this device's commits, but the local profile has no base: everything it lacks must
// not be read as a deletion (the head is never the merge base).
func TestOwnHistoryNoBaseMergeKeepsHeadValues(t *testing.T) {
	ctx := context.Background()
	mk, _ := crypt.NewMasterKey()
	keys, _ := crypt.DeriveKeys(mk)
	ms := &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}}
	srv := httptest.NewServer(ms.handler(t))
	defer srv.Close()
	a1, m1 := newDevice(t, srv, keys, "A")
	a2, m2 := newDevice(t, srv, keys, "A")
	writePrefs(t, m1, `"k1", "x"`, `"k2", "y"`)
	if _, err := a1.pushStaged(ctx, m1, nil); err != nil {
		t.Fatal(err)
	}
	writePrefs(t, m2, `"k3", "z"`)
	a2.Merger = &ThreeWay{AllowNoBase: true, Attempts: 3, Sleep: func(time.Duration) {}}
	if _, err := a2.pushStaged(ctx, m2, nil); err != nil {
		t.Fatal(err)
	}
	h := ms.heads[m1.LogicalID+"/common"]
	_, _, man, err := a2.LoadHeadManifest(ctx, m1.LogicalID, "common", h)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"k1", "k2", "k3"} {
		if _, ok := man.Prefs[k]; !ok {
			t.Errorf("%s lost: head prefs %v", k, man.Prefs)
		}
	}
}
