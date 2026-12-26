package engine

import (
	"strconv"
	"testing"
)

// Three histories from TestFuzzConflicts in which a write is replaced without a conflict, rightly: somebody put an
// earlier version back, so by value one side of the three-way merge had not changed. Item numbers are places in fzItems.
func TestGoingBackIsNoConflict(t *testing.T) {
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_MAX_FILE_BYTES", strconv.Itoa(keptLimit))
	op := func(id int, kind string, dev, arg, arg2 int) fzOp {
		return fzOp{ID: id, Kind: kind, Dev: dev, Arg: arg, Arg2: arg2}
	}
	for name, ops := range map[string][]fzOp{
		// C deletes a bookmark the head has deleted already; A's restored version then gets B's edit
		"same deletion twice": {
			op(8, "edit", 1, 18, 0), op(11, "sync", 1, 0, 0), op(14, "delete", 0, 4, 0), op(44, "restore", 0, 1908, 14591),
			op(46, "edit", 1, 4, 0), op(48, "delete", 2, 4, 0), op(59, "sync", 2, 0, 0),
		},
		// B restores a deleted file and deletes it again before syncing, then makes an older version current
		"deleted again before the sync": {
			op(1, "delete", 1, 1, 0), op(20, "uselocal", 0, 0, 0), op(27, "restore", 1, 41245, 21212), op(45, "delete", 1, 1, 0),
			op(48, "makecurrent", 1, 13677, 4323), op(51, "edit", 2, 1, 0),
		},
		// A makes current what B last synced, so B's restore that was waiting goes on top
		"head back at the base": {
			op(2, "edit", 2, 0, 0), op(4, "uselocal", 0, 0, 0), op(5, "delete", 1, 2, 0), op(14, "sync", 1, 0, 0),
			op(16, "sync", 2, 0, 0), op(17, "edit", 1, 0, 0), op(23, "restore", 1, 24458, 46714),
			op(28, "makecurrent", 0, 25716, 39234), op(29, "edit", 0, 10, 0), op(32, "sync", 0, 0, 0),
			op(33, "makecurrent", 0, 28678, 20767), op(48, "sync", 1, 0, 0), op(49, "resolve", 0, 51871, 25645),
			op(60, "edit", 2, 0, 0),
		},
	} {
		t.Run(name, func(t *testing.T) {
			if bad := fzRun(t, ops, false); bad != "" {
				t.Fatal(bad)
			}
		})
	}
}

// B deletes a file and has not synced when A answers an older conflict with "deleted", then writes the file anew. A
// never saw B's deletion, so B's sync is right to record it against the new content.
func TestUnsyncedDeletionAgainstNewContent(t *testing.T) {
	t.Setenv("FOXSYNC_TEST", "1")
	t.Setenv("FOXSYNC_TEST_MAX_FILE_BYTES", strconv.Itoa(keptLimit))
	op := func(id int, kind string, dev, arg, arg2 int) fzOp {
		return fzOp{ID: id, Kind: kind, Dev: dev, Arg: arg, Arg2: arg2}
	}
	if bad := fzRun(t, []fzOp{
		op(13, "edit", 1, 2, 0), op(16, "delete", 0, 2, 0), op(24, "sync", 1, 0, 0), op(26, "sync", 0, 0, 0),
		op(28, "delete", 1, 2, 0), op(45, "resolve", 0, 55394, 41339), op(50, "edit", 0, 2, 0),
	}, false); bad != "" {
		t.Fatal(bad)
	}
}
