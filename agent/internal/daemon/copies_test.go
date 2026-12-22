package daemon

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"foxsync/internal/api"
	"foxsync/internal/engine"
	"foxsync/internal/state"
)

// A usage limit refused one profile: another one with nothing to upload proves nothing about it.
func TestARefusalStaysWithItsCopy(t *testing.T) {
	d, _, _, _ := updDaemon(t, true)
	d.Opt.Notify = func(string, string) {}
	work := state.Mapping{LogicalID: "w", Path: "/p/work", Family: "firefox"}
	shop := state.Mapping{LogicalID: "s", Path: "/p/shop", Family: "firefox"}
	ae := &api.APIError{Status: 429, Code: "quota_exceeded", Quota: "storage_bytes"}
	idle := []engine.LayerResult{{Status: engine.StUnchanged}}
	copies := func() []string {
		n, err := d.St.RawQuotaNote()
		if err != nil || n == nil {
			return nil
		}
		return n.Copies
	}
	d.fail(&watch{}, work, "push", ae)
	d.clearQuota(shop, idle)
	if !slices.Equal(copies(), []string{work.Key()}) {
		t.Fatalf("another profile's round removed the note: %v", copies())
	}
	d.fail(&watch{}, shop, "push", ae)
	d.clearQuota(shop, []engine.LayerResult{{Status: engine.StPushed}})
	if !slices.Equal(copies(), []string{work.Key()}) {
		t.Fatalf("a commit of another profile: %v", copies())
	}
	d.clearQuota(work, []engine.LayerResult{{Status: engine.StUnchanged, Deferred: []string{"x"}}})
	if len(copies()) != 1 {
		t.Fatal("something of it is still waiting")
	}
	d.clearQuota(work, idle)
	if copies() != nil {
		t.Fatalf("its own round with nothing waiting ends it: %v", copies())
	}
}

// Finding C: a small upload of the same copy goes through while the refused file is locked by the open browser. The
// note (tray, app) stays.
func TestASmallCommitDoesNotEndARefusalWhileAFileWaits(t *testing.T) {
	d, _, _, _ := updDaemon(t, true)
	d.Opt.Notify = func(string, string) {}
	work := state.Mapping{LogicalID: "w", Path: "/p/work", Family: "firefox"}
	d.fail(&watch{}, work, "push", &api.APIError{Status: 429, Code: "quota_exceeded", Quota: "storage_bytes"})
	d.clearQuota(work, []engine.LayerResult{{Status: engine.StPushed}, {Status: engine.StUnchanged, Deferred: []string{"content-prefs.sqlite"}}})
	if n, err := d.St.RawQuotaNote(); err != nil || n == nil || !slices.Equal(n.Copies, []string{work.Key()}) || !n.Passed {
		t.Fatalf("the note went although a file still waits: %+v %v", n, err)
	}
}

// Stopping the program cancels what it is doing: nothing failed.
func TestStoppingIsNotAFailedSync(t *testing.T) {
	d, _, log, _ := updDaemon(t, true)
	m := state.Mapping{LogicalID: "w", Path: "/p/work", Family: "firefox"}
	d.fail(&watch{}, m, "sync", fmt.Errorf("Get \"https://x\": %w", context.Canceled))
	if strings.Contains(log.String(), "failed") {
		t.Fatalf("%s", log)
	}
}
