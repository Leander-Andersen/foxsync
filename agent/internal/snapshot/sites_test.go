package snapshot

import (
	"maps"
	"runtime"
	"strings"
	"testing"
	"time"

	"foxsync/internal/chromium"
)

func prefsDoc(t *testing.T, src string) map[string]any {
	t.Helper()
	d, err := chromium.ParsePrefs([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

const siteSrc = `{"partition":{"default_zoom_level":{"x":1.2239010857415449},"per_host_zoom_levels":{"x":{"example.org":{"zoom_level":0.52,"last_modified":"1"}},"app":{"other.example":{"zoom_level":3}}}},
"profile":{"content_settings":{"exceptions":{
 "notifications":{"https://a.example.com:443,*":{"setting":1,"last_visited":"9"},"https://b.example.com:443,*":{"setting":2},
   "https://once.example.com:443,*":{"setting":1,"expiration":"13400000000000000"},"https://session.example.com:443,*":{"setting":1,"session_model":2},
   "chrome-extension://abc,*":{"setting":1},"file:///home/alice/x,*":{"setting":1},"https://ask.example.com,*":{"setting":3},"*,*":{"setting":1}},
 "cookies":{"*,[*.]c.example.net":{"setting":1},"[*.]d.example.net,*":{"setting":4}},
 "usb_chooser_data":{"https://a.example.com,*":{"setting":1}},"site_engagement":{"https://a.example.com,*":{"setting":{"rawScore":3}}}}}}}`

// Only the person's decisions for web sites and zoom travel.
func TestReadSites(t *testing.T) {
	want := map[string]string{"foxsync.site.read.zoom": "1", "foxsync.site.read.perm": "1", "foxsync.site.zoom": "1.2239010857415449", "foxsync.site.zoom/example.org": "0.52",
		"foxsync.site.perm/notifications/https://a.example.com:443,*": "1", "foxsync.site.perm/notifications/https://b.example.com:443,*": "2",
		"foxsync.site.perm/cookies/*,[*.]c.example.net": "1", "foxsync.site.perm/cookies/[*.]d.example.net,*": "4"}
	if got := ReadSites(prefsDoc(t, siteSrc)); !maps.Equal(got, want) {
		t.Fatalf("%v", got)
	}
}

// A layer is applied like any synced setting, to the decisions only; an unknown shape is left as it is; a section the
// writer did not read is not touched.
func TestWriteSites(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("zoom and permissions are synced on Linux only")
	}
	layer := map[string]any{"foxsync.site.read.zoom": "1", "foxsync.site.read.perm": "1", "foxsync.site.zoom/new.example": "2.5",
		"foxsync.site.perm/notifications/https://b.example.com:443,*": "1", "foxsync.site.perm/popups/https://p.example.com:443,*": "2",
		"foxsync.site.perm/usb_guard/https://x.example,*": "1", "foxsync.site.perm/popups/*,*": "1"}
	doc := prefsDoc(t, siteSrc)
	if !writeSites(doc, layer, time.Now()) {
		t.Fatal("nothing changed")
	}
	want := map[string]string{}
	for k, v := range layer {
		if !strings.Contains(k, "usb") && !strings.HasSuffix(k, "*,*") {
			want[k] = v.(string)
		}
	}
	if got := ReadSites(doc); !maps.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	out, _ := chromium.Marshal(doc)
	for _, kept := range []string{"once.example.com", "session.example.com", "chrome-extension://abc", "usb_chooser_data", "site_engagement", `"app"`} {
		if !strings.Contains(string(out), kept) {
			t.Fatalf("lost: %s", kept)
		}
	}
	if writeSites(doc, layer, time.Now()) {
		t.Fatal("the same layer changed something again")
	}
	doc = prefsDoc(t, siteSrc)
	if writeSites(doc, map[string]any{}, time.Now()) {
		t.Fatal("a layer from a writer that read nothing removed something")
	}
	odd := `{"partition":{"per_host_zoom_levels":{"x":[1]}},"profile":{"content_settings":{"exceptions":{"popups":[1],"sound":{"https://a.example.com,*":"new shape"}}}}}`
	doc = prefsDoc(t, odd)
	writeSites(doc, map[string]any{"foxsync.site.read.zoom": "1", "foxsync.site.read.perm": "1", "foxsync.site.zoom/a.example": "1",
		"foxsync.site.perm/popups/https://a.example.com,*": "1", "foxsync.site.perm/sound/https://a.example.com,*": "2"}, time.Now())
	if out, _ := chromium.Marshal(doc); strings.Contains(string(out), `"setting":`) || strings.Contains(string(out), `"zoom_level":`) {
		t.Fatalf("an unknown shape was rewritten: %s", out)
	}
}

func TestCarrySites(t *testing.T) {
	base := &Manifest{Prefs: map[string]any{"foxsync.site.read.zoom": "1", "foxsync.site.zoom/a.example": "1", "foxsync.site.read.perm": "1", "foxsync.site.perm/popups/https://a.example,*": "1", "bookmark_bar.x": "1"}}
	man := &Manifest{Prefs: map[string]any{"foxsync.site.read.perm": "1"}}
	CarrySites(man, base)
	if _, ok := man.Prefs["foxsync.site.zoom/a.example"]; !ok || len(man.Prefs) != 3 {
		t.Fatalf("%v", man.Prefs)
	}
}
