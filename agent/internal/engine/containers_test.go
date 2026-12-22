package engine

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/crypt"
	"foxsync/internal/state"
)

// A computer joins with a container of its own under the number the synced profile uses for another one.
func TestContainersAtTheFirstLink(t *testing.T) {
	ctx := context.Background()
	mk, _ := crypt.NewMasterKey()
	keys, err := crypt.DeriveKeys(mk)
	if err != nil {
		t.Fatal(err)
	}
	doc := func(name string) []byte {
		return []byte(`{"version":5,"lastUserContextId":6,"identities":[{"userContextId":6,"name":"` + name + `","tag":"` + name + `"}]}`)
	}
	for _, c := range []struct {
		intent, spoil string
	}{{state.TransferAdopt, ""}, {state.TransferMerge, ""}, {state.TransferAdopt, "cookies"}} {
		t.Run(c.intent+c.spoil, func(t *testing.T) {
			srv := httptest.NewServer((&memServer{heads: map[string]string{}, snaps: map[string]map[string]any{}, blobs: map[string][]byte{}}).handler(t))
			t.Cleanup(srv.Close)
			var d [2]*fzDev
			for i, name := range []string{"Shop", "Work"} {
				e, m := newDevice(t, srv, keys, fzDev2Name(i))
				d[i] = &fzDev{e: e, m: m}
				if err := os.WriteFile(filepath.Join(m.Path, "containers.json"), doc(name), 0o600); err != nil {
					t.Fatal(err)
				}
				ctCookies(t, d[i], `CREATE TABLE moz_cookies (id INTEGER PRIMARY KEY, originAttributes TEXT, name TEXT, value TEXT)`)
				ctCookies(t, d[i], `INSERT INTO moz_cookies (originAttributes, name, value) VALUES ('^userContextId=6','c',?)`, name)
				writePrefs(t, m, `user_pref("a.b", "c");`)
			}
			if o := d[0].e.SyncProfile(ctx, d[0].m); o.Err != nil {
				t.Fatal(o.Err)
			}
			b := d[1]
			if c.spoil != "" {
				if err := os.WriteFile(filepath.Join(b.m.Path, "cookies.sqlite"), []byte("not a database"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := b.e.FirstTransfer(ctx, b.m, c.intent); err != nil {
				t.Fatal(err)
			}
			got, _ := os.ReadFile(filepath.Join(b.m.Path, "containers.json"))
			if c.spoil != "" {
				// nothing could be moved: the profile keeps its own file
				if string(got) != string(doc("Work")) {
					t.Errorf("containers.json changed: %s", got)
				}
				return
			}
			for _, o := range []*fzDev{b, b, d[0]} {
				if r := o.e.SyncProfile(ctx, o.m); r.Err != nil || r.Conflict != nil {
					t.Fatal(r.Err, r.Conflict)
				}
			}
			if ck := ctCookies(t, b, ""); ck["^userContextId=7 c"] != "Work" || len(ck) != 1 {
				t.Errorf("cookies of B: %v", ck)
			}
			if ck := ctCookies(t, d[0], ""); ck["^userContextId=6 c"] != "Shop" || len(ck) != 1 {
				t.Errorf("cookies of A: %v", ck)
			}
			for i, x := range d {
				doc, _ := ctRead(t, x)
				var l []string
				for _, id := range doc.Identities {
					l = append(l, id.Name)
				}
				if strings.Join(l, " ") != "Shop Work" || doc.Identities[1].ID != 7 {
					t.Errorf("computer %d: %+v", i, doc.Identities)
				}
			}
		})
	}
}
