package engine

import (
	"testing"

	"foxsync/internal/discover"
)

func TestResolveLocalIgnoresCaseOnlyAsFallback(t *testing.T) {
	t.Parallel()
	ps := []discover.Profile{
		{Path: "/h/.waterfox/a.User", Name: "User", Family: "waterfox"},
		{Path: "/h/.mozilla/firefox/b.Work", Name: "Work", Family: "firefox"},
		{Path: "/h/.mozilla/firefox/c.work", Name: "work", Family: "firefox"},
	}
	if p, err := ResolveLocal(ps, "user"); err != nil || p.Name != "User" {
		t.Fatalf("user: %v %v", p, err)
	}
	if p, err := ResolveLocal(ps, "WATERFOX:user"); err != nil || p.Name != "User" {
		t.Fatalf("family: %v %v", p, err)
	}
	// an exact match wins over case-insensitive ones
	if p, err := ResolveLocal(ps, "work"); err != nil || p.Path != "/h/.mozilla/firefox/c.work" {
		t.Fatalf("exact: %v %v", p, err)
	}
	if _, err := ResolveLocal(ps, "WORK"); err == nil {
		t.Fatal("WORK should be ambiguous")
	}
}
