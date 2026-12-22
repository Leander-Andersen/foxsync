package engine

import (
	"reflect"
	"testing"
)

func TestSkippedChangesLogsEachProblemOnce(t *testing.T) {
	t.Parallel()
	a := "skipped suggest.sqlite: cannot be read (no such collation sequence: i18n_collate (257))"
	b := "skipped suggest.sqlite: cannot be read (database disk image is malformed)"
	c := "skipped other.sqlite: cannot be read (x)"

	// first time: new
	fresh, rec := SkippedChanges([]LayerResult{{Skipped: []string{a}}})
	if !reflect.DeepEqual(fresh, []string{a}) || rec != nil {
		t.Fatalf("first: fresh=%v recovered=%v", fresh, rec)
	}
	// same error again: silent
	fresh, rec = SkippedChanges([]LayerResult{{Skipped: []string{a}, SkippedBefore: []string{a}}})
	if fresh != nil || rec != nil {
		t.Fatalf("unchanged: fresh=%v recovered=%v", fresh, rec)
	}
	// the error changed: logged again, not "recovered"
	fresh, rec = SkippedChanges([]LayerResult{{Skipped: []string{b}, SkippedBefore: []string{a}}})
	if !reflect.DeepEqual(fresh, []string{b}) || rec != nil {
		t.Fatalf("changed: fresh=%v recovered=%v", fresh, rec)
	}
	// one recovered, one still failing
	fresh, rec = SkippedChanges([]LayerResult{{Skipped: []string{c}, SkippedBefore: []string{a, c}}})
	if fresh != nil || !reflect.DeepEqual(rec, []string{"suggest.sqlite"}) {
		t.Fatalf("recovered: fresh=%v recovered=%v", fresh, rec)
	}
}
