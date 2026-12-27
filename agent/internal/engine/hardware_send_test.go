//go:build !windows

package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"foxsync/internal/api"
)

// One failed send must not leave the computer asking for approval without its parts.
func TestEnrollHardwareIsTriedThreeTimes(t *testing.T) {
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		posts++
		w.WriteHeader(503)
		_, _ = w.Write([]byte(`{"error":"try_again"}`))
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	enrollHardware(context.Background(), api.New(u, nil), &api.EnrollStart{DeviceCode: "fsd_x", HWSalt: strings.Repeat("a", 64)})
	if posts != 3 {
		t.Fatalf("posted %d times", posts)
	}
}

// A scan that hangs cannot be stopped; a second one must not be started beside it.
func TestNoSecondScanWhileOneHangs(t *testing.T) {
	scanning.Store(true)
	defer scanning.Store(false)
	_, err := readHardware(context.Background(), strings.Repeat("a", 64))
	if err == nil || !strings.Contains(err.Error(), "has not ended") {
		t.Fatalf("a second scan was started: %v", err)
	}
}

// What a refused computer shows: the code to read out, and nothing about what was recognised.
func TestBlockedMessageNamesTheCode(t *testing.T) {
	msg := blockedErr("ABCD-2345").Error()
	if !strings.Contains(msg, "ABCD-2345") || !strings.Contains(msg, "administrator has blocked this computer") {
		t.Fatal(msg)
	}
}
