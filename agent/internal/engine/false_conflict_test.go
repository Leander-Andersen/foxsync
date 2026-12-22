package engine

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// The smallest cases of the false conflicts the randomized test (fuzz_conflict_test.go) found, one per cause. Every step
// is judged by that test's oracle: a conflict is false when one of its two values was made with knowledge of the other.

func fzPlay(t *testing.T, steps ...string) *fzWorld {
	t.Helper()
	return fzPlayMode(t, fzMode, steps...)
}

func fzPlayMode(t *testing.T, mode os.FileMode, steps ...string) *fzWorld {
	t.Helper()
	w := newFzWorldMode(t, mode)
	for i, s := range steps {
		var dev, kind, item string
		n := 0
		_, _ = fmt.Sscan(s, &dev, &kind, &item)
		op := fzOp{ID: i + 1, Kind: kind, Dev: int(dev[0] - 'A')}
		if _, err := fmt.Sscan(item, &n); err == nil {
			op.Arg = n
		}
		for k, it := range fzItems {
			if it.name == item {
				op.Arg = k
			}
		}
		if kind == "open" {
			op.Arg = 1 // nothing is locked exclusively
		}
		w.step(op)
		if len(w.bad) > 0 {
			t.Fatalf("after %q: %s", strings.Join(steps[:i+1], ", "), w.bad[0])
		}
	}
	w.finish()
	if len(w.bad) > 0 {
		t.Fatalf("after %q and closing everything: %s", strings.Join(steps, ", "), w.bad[0])
	}
	return w
}

// A browser that only opened and closed a database (or rewrote a row with the same value) has not changed it.
func TestFalseConflictDatabaseOnlyOpened(t *testing.T) {
	t.Parallel()
	for _, item := range []string{"db-a", "db-all"} {
		t.Run(item, func(t *testing.T) { t.Parallel(); fzPlay(t, "B open", "B close", "A edit "+item, "A sync", "B sync") })
		t.Run(item+" still open", func(t *testing.T) { t.Parallel(); fzPlay(t, "B open", "B touch", "A edit "+item, "A sync", "B sync") })
	}
	t.Run("add-on database", func(t *testing.T) {
		t.Parallel()
		fzPlay(t, "C open", "C close", "B edit addondb-b", "B sync", "C sync")
	})
}

// The permissions of a file differ per computer (umask 002 gives 0664, a restore writes 0644, Windows says 0666): they
// are not a change. The edit of B's own file makes the layer count as changed.
func TestFalseConflictFileMode(t *testing.T) {
	t.Parallel()
	for _, mode := range []uint32{0o664, 0o666} {
		t.Run(fmt.Sprintf("%o file", mode), func(t *testing.T) {
			t.Parallel()
			fzPlayMode(t, fzPerm(mode), "B edit note-b", "A edit note-a", "A sync", "B sync")
		})
		t.Run(fmt.Sprintf("%o deleted", mode), func(t *testing.T) {
			t.Parallel()
			fzPlayMode(t, fzPerm(mode), "B edit css-b", "A delete css-a", "A sync", "B sync")
		})
		t.Run(fmt.Sprintf("%o add-on file", mode), func(t *testing.T) {
			t.Parallel()
			fzPlayMode(t, fzPerm(mode), "B edit addonfile-b", "A edit addonfile-a", "A sync", "B sync")
		})
	}
}

// One request of a push fails. A file that is merged by content must not turn into a whole-file conflict because its
// content could not be downloaded at that moment.
func TestFalseConflictFailedDownloadWhileMerging(t *testing.T) {
	t.Parallel()
	for n := 1; n <= 24; n++ {
		t.Run(fmt.Sprintf("request %d", n), func(t *testing.T) {
			t.Parallel()
			fzPlay(t, "A edit container-a", "A sync", "B edit container-b", fmt.Sprintf("B fail %d", n), "B sync")
		})
	}
}

// The server stored a commit but its answer never arrived. The computer's next edit of the same value must not compete
// with its own earlier one.
func TestFalseConflictLostAnswer(t *testing.T) {
	t.Parallel()
	t.Run("plain push", func(t *testing.T) {
		t.Parallel()
		fzPlay(t, "C edit pref-c", "C lostanswer", "C edit pref-c", "C sync")
	})
	t.Run("deleted after", func(t *testing.T) {
		t.Parallel()
		fzPlay(t, "C edit note-c", "C lostanswer", "C delete note-c", "C sync")
	})
	t.Run("somebody else pushed on top", func(t *testing.T) {
		t.Parallel()
		fzPlay(t, "C edit css-c", "C lostanswer", "A sync", "A edit css-a", "A sync", "C edit css-c", "C sync")
	})
	t.Run("another computer changed it knowingly", func(t *testing.T) {
		t.Parallel()
		fzPlay(t, "C edit css-all", "C lostanswer", "A sync", "A edit css-all", "A sync", "C sync")
	})
	t.Run("merge, browser open", func(t *testing.T) {
		t.Parallel()
		fzPlay(t, "A edit pref-a", "A sync", "C open", "C edit pref-c", "C lostanswer", "C edit pref-c", "C sync")
	})
	t.Run("restart in between", func(t *testing.T) {
		t.Parallel()
		fzPlay(t, "C edit pref-c", "C lostanswer", "C restart", "C edit pref-c", "C sync")
	})
	t.Run("a real conflict is still recorded", func(t *testing.T) {
		t.Parallel()
		w := fzPlay(t, "C edit css-all", "C lostanswer", "A edit css-all", "A sync", "C sync")
		if cv, err := w.d[0].e.Conflicts(w.ctx, w.d[0].m.LogicalID); err != nil || len(cv) != 1 {
			t.Fatalf("want the one real conflict, got %d %v", len(cv), err)
		}
	})
}

// Bookmarks written into places.sqlite by a restore make it differ from the snapshot; opening and closing the browser
// then must not make a commit.
func TestNoCommitAfterOnlyOpeningTheBrowser(t *testing.T) {
	t.Parallel()
	fzPlay(t, "B open", "B close", "B sync")
	fzPlay(t, "A edit bookmark-a", "A sync", "B sync", "B open", "B sync", "B close", "B sync")
}

// Real concurrent changes of every kind are still recorded (the fixes for the above must not hide them).
func TestRealConflictsAreStillRecorded(t *testing.T) {
	t.Parallel()
	for _, mode := range []uint32{0o644, 0o664} {
		for _, it := range fzItems {
			if it.owner != -1 {
				continue
			}
			for _, open := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s %o open=%v", it.name, mode, open), func(t *testing.T) {
					t.Parallel()
					steps := []string{"A edit " + it.name, "B edit " + it.name, "A sync", "B sync"}
					if open {
						steps = append([]string{"A open", "B open"}, steps...)
					}
					w := fzPlayMode(t, fzPerm(mode), steps...)
					if cv, err := w.d[0].e.Conflicts(w.ctx, w.d[0].m.LogicalID); err != nil || len(cv) != 1 {
						t.Fatalf("want one conflict, got %d %v", len(cv), err)
					}
				})
			}
		}
	}
}

// Content that is damaged for good must not stop this layer's pushes forever; only a failure that may pass does.
func TestDamagedContentDoesNotStopAMerge(t *testing.T) {
	t.Parallel()
	s := newStickRig(t)
	if err := s.a.SyncProfile(s.ctx, s.ma).Err; err != nil {
		t.Fatal(err)
	}
	dropCache(t, s.a)
	id := s.headBlob()
	good := s.ms.blobs[id]
	s.ms.blobs[id] = []byte("damaged")
	st := &engStore{ctx: s.ctx, e: s.a}
	if _, err := st.Get(id); err == nil || st.err != nil {
		t.Errorf("damaged: err=%v, stops the push: %v", err, st.err)
	}
	s.ms.blobs[id] = good
	stop := s.failPath("/api/blobs/"+id, 0, transientFaults["server error"])
	defer stop()
	if _, err := st.Get(id); err == nil || st.err == nil {
		t.Errorf("server error: err=%v, stops the push: %v", err, st.err)
	}
}
