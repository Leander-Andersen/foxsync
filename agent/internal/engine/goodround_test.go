package engine

import (
	"context"
	"net/http/httptest"
	"testing"

	"foxsync/internal/crypt"
)

// foxsync doctor counts a failure as got over by these times, so whoever syncs (background, CLI, app) records them and
// a round that failed records nothing.
func TestGoodRoundsAreRecorded(t *testing.T) {
	mk, _ := crypt.NewMasterKey()
	keys, _ := crypt.DeriveKeys(mk)
	ms := &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}}
	srv := httptest.NewServer(ms.handler(t))
	defer srv.Close()
	ctx := context.Background()
	a, ma := newDevice(t, srv, keys, "A")
	b, mb := newDevice(t, srv, keys, "B")
	writePrefs(t, ma, `"k", "v"`)
	if _, err := a.PushProfile(ctx, ma); err != nil {
		t.Fatal(err)
	}
	if a.St.Time("goodpush", ma.Key()) == 0 || a.St.Time("goodsync", ma.Key()) != 0 {
		t.Fatal("an upload round is a push and not a sync")
	}
	if o := a.SyncProfile(ctx, ma); o.Err != nil {
		t.Fatal(o.Err)
	}
	if a.St.Time("goodsync", ma.Key()) == 0 {
		t.Fatal("the sync was not recorded")
	}
	if _, err := b.FirstTransfer(ctx, mb, "adopt"); err != nil {
		t.Fatal(err)
	}
	if b.St.Time("goodsync", mb.Key()) == 0 {
		t.Fatal("the first transfer was not recorded")
	}
	// S2: changes downloaded and not applied (the browser is open) are an upload round, not a sync
	writePrefs(t, ma, `"k", "newer"`)
	if o := a.SyncProfile(ctx, ma); o.Err != nil || !o.Complete() {
		t.Fatal(o.Err)
	}
	_ = b.St.SetTime("goodsync", mb.Key(), 1)
	_ = b.St.SetTime("goodpush", mb.Key(), 1)
	release := holdProfileOpen(t, mb.Path)
	o := b.SyncProfile(ctx, mb)
	release()
	if o.Err != nil || !o.Unapplied || o.Complete() {
		t.Fatalf("%+v", o)
	}
	if b.St.Time("goodsync", mb.Key()) != 1 || b.St.Time("goodpush", mb.Key()) == 1 || b.St.Time("gooddrain", mb.Key()) == 0 {
		t.Fatal("an unapplied sync is a push only")
	}
	srv.Close()
	_ = a.St.SetTime("goodpush", ma.Key(), 1)
	_ = a.St.SetTime("goodsync", ma.Key(), 1)
	writePrefs(t, ma, `"k", "w"`)
	_, _ = a.PushProfile(ctx, ma)
	_ = a.SyncProfile(ctx, ma)
	if a.St.Time("goodpush", ma.Key()) != 1 || a.St.Time("goodsync", ma.Key()) != 1 {
		t.Fatal("a failed round was recorded as good")
	}
}
