package api

import (
	"net/http"
	"testing"
	"time"
)

func TestServerNowFollowsTheDateHeader(t *testing.T) {
	h := http.Header{}
	h.Set("Date", time.Now().Add(-2*time.Hour).UTC().Format(http.TimeFormat))
	noteDate(h)
	got := ServerNow()
	want := time.Now().Add(-2 * time.Hour).Unix()
	if got < want-2 || got > want+3 {
		t.Fatalf("server now %d, want about %d", got, want)
	}
	serverDate.Store(0)
	if ServerNow() != 0 {
		t.Fatal("no Date header seen: unknown")
	}
	noteDate(http.Header{}) // an answer without a Date header changes nothing
	if ServerNow() != 0 {
		t.Fatal("a missing header was taken for a time")
	}
}
