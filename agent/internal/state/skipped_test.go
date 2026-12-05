package state

import (
	"reflect"
	"testing"
)

func TestSkippedRoundTrip(t *testing.T) {
	s := testState(t)
	if got := s.Skipped("p", "common"); got != nil {
		t.Fatalf("empty = %v", got)
	}
	prev, err := s.SetSkipped("p", "common", []string{"skipped a: cannot be read (x)", "skipped b: cannot be read (y)"})
	if err != nil || prev != nil {
		t.Fatalf("first set: prev=%v err=%v", prev, err)
	}
	if got := s.Skipped("p", "common"); len(got) != 2 {
		t.Fatalf("got %v", got)
	}
	if got := s.Skipped("p", "firefox"); got != nil {
		t.Fatalf("other layer = %v", got)
	}
	prev, err = s.SetSkipped("p", "common", nil) // the files read fine again
	if err != nil || !reflect.DeepEqual(prev, []string{"skipped a: cannot be read (x)", "skipped b: cannot be read (y)"}) {
		t.Fatalf("clear: prev=%v err=%v", prev, err)
	}
	if got := s.Skipped("p", "common"); got != nil {
		t.Fatalf("not cleared: %v", got)
	}
}
