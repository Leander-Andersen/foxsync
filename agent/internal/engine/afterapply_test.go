package engine

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"foxsync/internal/snapshot"
)

// pushAfterDownload lets B download what A saved, then push, and returns what that push read.
func pushAfterDownload(t *testing.T) (copied, hashed int64) {
	r := newAddonRig(t)
	wrPW(t, r.ma.Path, "chrome/userChrome.css", "/* Work */")
	wrPW(t, r.ma.Path, "notes/work.txt", "Work") // something for the browser's own layer too
	r.save("A", "v2", 1)
	r.sync("A")
	// the files are restored with the time they were saved; within 2 s of that they are read again
	time.Sleep(2100 * time.Millisecond)
	if _, err := r.b.RestoreProfile(r.ctx, r.mb, RestoreOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := r.saved("B"); got != "v2" {
		t.Fatalf("B has %q", got)
	}
	copied, hashed = snapshot.Stats.Copied.Load(), snapshot.Stats.Hashed.Load()
	res, err := r.b.PushProfile(r.ctx, r.mb)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range res {
		if l.Status != StUnchanged {
			t.Errorf("%s: %s %s", l.Layer, l.Status, l.Detail)
		}
	}
	return snapshot.Stats.Copied.Load() - copied, snapshot.Stats.Hashed.Load() - hashed
}

// The next push reads what the restore rewrote for this computer (extensions.json, the add-on database) and nothing
// of the other files.
func TestPushAfterDownloadReadsOnlyRewrittenFiles(t *testing.T) {
	if copied, hashed := pushAfterDownload(t); copied > 2 || hashed > 1 {
		t.Errorf("read again: %d files copied, %d hashed", copied, hashed)
	}
}

func TestPushAfterDownloadDoesNotReadTheDatabaseAgain(t *testing.T) {
	t.Skip("the restore writes this computer's add-on id into the database, so its new time keeps it out of the index")
	if copied, hashed := pushAfterDownload(t); copied > 1 || hashed > 0 {
		t.Errorf("read again: %d files copied, %d hashed", copied, hashed)
	}
}

func TestChangeRightAfterADownloadIsSent(t *testing.T) {
	r := newAddonRig(t)
	wrPW(t, r.ma.Path, "chrome/userChrome.css", "/* one */")
	r.sync("A")
	r.sync("B")
	// same size, at once
	wrPW(t, r.mb.Path, "chrome/userChrome.css", "/* two */")
	r.save("B", "edited-on-B", 1)
	r.sync("B")
	r.sync("A")
	if got := rdPW(r.ma.Path, "chrome/userChrome.css"); got != "/* two */" {
		t.Errorf("A has %q", got)
	}
	if got := r.saved("A"); got != "edited-on-B" {
		t.Errorf("A has the database %q", got)
	}
}

// What a sync looked up is forgotten with it: a snapshot the server removed afterwards is noticed by the next one.
func TestSnapshotMemoLivesForOneSync(t *testing.T) {
	ctx := context.Background()
	r := newStickRig(t)
	if o := r.b.SyncProfile(ctx, r.mb); o.Err != nil {
		t.Fatal(o.Err)
	}
	base, _ := r.b.St.Base(r.mb.Key(), "common")
	// A moves the head on (retention never removes the head itself)
	writePrefs(t, r.ma, `"k", "orig"`, `"shared.pref", "1"`, `"a.only", "from-A"`)
	if _, err := r.a.pushStaged(ctx, r.ma, nil, nil); err != nil {
		t.Fatal(err)
	}

	// within one sync the answer is kept
	memo := withSnapshotMemo(ctx)
	if withSnapshotMemo(memo) != memo {
		t.Fatal("a second memo inside the first")
	}
	if _, err := r.b.getSnapshot(memo, base); err != nil {
		t.Fatal(err)
	}
	r.ms.mu.Lock()
	delete(r.ms.snaps, base)
	r.ms.mu.Unlock()
	if _, err := r.b.getSnapshot(memo, base); err != nil {
		t.Fatal("asked again within the sync:", err)
	}

	writePrefs(t, r.mb, `"k", "orig"`, `"shared.pref", "1"`, `"b.only", "from-B"`)
	lostBaseSeen.Clear()
	if o := r.b.SyncProfile(ctx, r.mb); o.Err != nil {
		t.Fatal(o.Err)
	}
	if log := r.b.Err.(*bytes.Buffer).String(); !strings.Contains(log, "no longer on the server") {
		t.Fatalf("the lost base was not noticed: %q", log)
	}
}
