package engine

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"foxsync/internal/crypt"
	"foxsync/internal/policy"
)

// A setting that stopped travelling keeps what is stored of it, so an agent with the older rules does not take it away
// from its profile, and this computer's own value is left alone (DESIGN section 119).
func TestRetiredSettingStaysStored(t *testing.T) {
	// a consent, and two settings that delete when the browser closes (the second by a glob rule)
	for name, rule := range map[string]string{
		"browser.smartwindow.tos.consentTime": "browser.smartwindow.tos.consentTime",
		"privacy.sanitize.sanitizeOnShutdown": "privacy.sanitize.sanitizeOnShutdown",
		"privacy.clearOnShutdown_v2.cache":    "privacy.clearOnShutdown_v2.*",
	} {
		t.Run(name, func(t *testing.T) { retiredStays(t, name, rule) })
	}
}

func retiredStays(t *testing.T, name, rule string) {
	ctx := context.Background()
	mk, _ := crypt.NewMasterKey()
	keys, err := crypt.DeriveKeys(mk)
	if err != nil {
		t.Fatal(err)
	}
	ms := &memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}}
	srv := httptest.NewServer(ms.handler(t))
	defer srv.Close()
	a, m := newDevice(t, srv, keys, "A")
	older, err := policy.Parse(bytes.Replace(policy.EmbeddedBytes(), []byte(`"pref:`+rule+`"`), []byte(`"pref:nothing.of.the.kind"`), 1))
	if err != nil {
		t.Fatal(err)
	}
	a.Pol = older
	stored := func() any {
		for _, l := range layersOf(m) {
			man, err := a.syncedBefore(ctx, m, l.Name)
			if err != nil {
				t.Fatal(err)
			}
			if man != nil && man.Prefs[name] != nil {
				return man.Prefs[name]
			}
		}
		return nil
	}
	writePrefs(t, m, `"`+name+`", "then"`, `"shared.pref", "1"`)
	if _, err := a.pushStaged(ctx, m, nil, nil); err != nil {
		t.Fatal(err)
	}
	before := stored()
	if before == nil {
		t.Fatal("the older rules did not send it")
	}
	a.Pol = policy.Embedded()
	time.Sleep(1100 * time.Millisecond)
	writePrefs(t, m, `"`+name+`", "now"`, `"shared.pref", "2"`)
	if _, err := a.pushStaged(ctx, m, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := stored(); got != before {
		t.Fatalf("stored: %v, was %v", got, before)
	}
}
