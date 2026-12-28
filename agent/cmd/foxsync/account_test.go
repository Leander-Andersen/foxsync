package main

import (
	"context"
	"strings"
	"testing"
)

type allows bool

func (a allows) OwnDeletionAllowed(context.Context) (bool, error) { return bool(a), nil }

// "account delete" deletes nothing itself: it opens the website, or says whom to ask.
func TestAccountDelete(t *testing.T) {
	for _, on := range []bool{false, true} {
		var opened []string
		var out strings.Builder
		if err := accountDelete(context.Background(), allows(on), "https://foxsync.example.org/", func(u string) { opened = append(opened, u) }, &out); err != nil {
			t.Fatal(err)
		}
		if on && (len(opened) != 1 || opened[0] != "https://foxsync.example.org/app/#/settings" || !strings.Contains(out.String(), "Nothing has been deleted")) {
			t.Fatalf("on: %v %q", opened, out.String())
		}
		if !on && (len(opened) != 0 || !strings.Contains(out.String(), "administrator")) {
			t.Fatalf("off: %v %q", opened, out.String())
		}
	}
}
