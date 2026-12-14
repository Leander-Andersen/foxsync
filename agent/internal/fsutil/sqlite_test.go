package fsutil

import (
	"net/url"
	"testing"
)

func TestSQLiteURI(t *testing.T) {
	q := url.Values{"mode": {"ro"}}
	for _, c := range []struct {
		path    string
		windows bool
		want    string
	}{
		{`/home/alice/.mozilla/firefox/abc.default/places.sqlite`, false, "file:///home/alice/.mozilla/firefox/abc.default/places.sqlite?mode=ro"},
		{`/tmp/a?b#c/places.sqlite`, false, "file:///tmp/a%3Fb%23c/places.sqlite?mode=ro"},
		{`C:\Users\Alice\AppData\Roaming\Mozilla\Firefox\Profiles\abc.Work\places.sqlite`, true, "file:///C:/Users/Alice/AppData/Roaming/Mozilla/Firefox/Profiles/abc.Work/places.sqlite?mode=ro"},
		{`C:\Users\Alice Smith\x.db`, true, "file:///C:/Users/Alice%20Smith/x.db?mode=ro"},
	} {
		if got := sqliteURI(c.path, c.windows, q); got != c.want {
			t.Errorf("sqliteURI(%q, windows=%v) = %q, want %q", c.path, c.windows, got, c.want)
		}
	}
}
