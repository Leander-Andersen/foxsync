package engine

import (
	"testing"
	"time"

	"foxsync/internal/api"
)

func TestCachedHeadFromProfileList(t *testing.T) {
	t.Parallel()
	e := &Engine{ks: newKeyState()}
	id := "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	h := "01ARZ3NDEKTSV4RRFFQ69G5FAW"
	e.ks.setHeads([]api.Profile{{ID: id, Heads: map[string]*string{"common": &h, "firefox": nil}}})
	e.ks.listedAt = time.Now()
	if got, ok := e.cachedHead(id, "common", time.Minute); !ok || got != h {
		t.Fatalf("common head = %q %v", got, ok)
	}
	if got, ok := e.cachedHead(id, "firefox", time.Minute); !ok || got != "" {
		t.Fatalf("an empty layer is a known empty head, got %q %v", got, ok)
	}
	if _, ok := e.cachedHead(id, "waterfox", time.Minute); ok {
		t.Fatal("a layer the list did not mention must be asked of the server")
	}
	if _, ok := e.cachedHead("other", "common", time.Minute); ok {
		t.Fatal("unknown profile must be asked of the server")
	}
	e.ks.listedAt = time.Now().Add(-3 * time.Minute)
	if _, ok := e.cachedHead(id, "common", 2*time.Minute); ok {
		t.Fatal("a list older than maxAge must not be used")
	}
}
