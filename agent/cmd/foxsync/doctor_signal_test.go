//go:build !windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"filippo.io/age"

	"foxsync/internal/state"
)

// Closing the terminal (SIGHUP) while the sign-in is under way: it finishes and the new token is saved.
func TestDoctorSurvivesAClosedTerminal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOXSYNC_HOME", home)
	next := "fsr_" + strings.Repeat("1", 43)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/policy" {
			_, _ = w.Write([]byte("{}"))
			return
		}
		if q.URL.Path != "/api/token" {
			w.WriteHeader(404)
			return
		}
		_ = syscall.Kill(os.Getpid(), syscall.SIGHUP)
		time.Sleep(300 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "fsa_" + strings.Repeat("A", 43), "expires_in": 900, "refresh_token": next})
	}))
	defer srv.Close()
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveConfig(&state.Config{Server: srv.URL, DeviceID: "01M00000000000000000000009"}); err != nil {
		t.Fatal(err)
	}
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDeviceIdentity(id); err != nil {
		t.Fatal(err)
	}
	if err := st.RefreshStore().Save("fsr_" + strings.Repeat("0", 43)); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	_ = run(context.Background(), []string{"doctor"}, strings.NewReader(""), &out, io.Discard)
	b, err := os.ReadFile(filepath.Join(st.Env.DataDir, "refresh_token"))
	if err != nil || strings.TrimSpace(string(b)) != next {
		t.Fatalf("the rotated token was not saved: %q %v", b, err)
	}
}
