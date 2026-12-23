package merge

import (
	"strings"
	"testing"
)

// An older version that renamed one of Firefox's own above number 4 (by merging its own container into that number)
// made a second container: above 4 numbers are given out again, so it is no rename.
func TestIdentifyHealsAMovedDefaultRenamedByAnOlderVersion(t *testing.T) {
	d, err := ReadContainers([]byte(`{"version":5,"identities":[{"userContextId":7,"name":"Bank","l10nId":"user-context-shopping","foxsyncId":"x","foxsyncName":"l:user-context-shopping"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	d.Identify(nil, true)
	to, ok := d.Find("x")
	if !ok || to != 7 || len(d.Numbers()) != 2 {
		t.Fatalf("%s", d.Marshal())
	}
	if e := string(d.Entry(7)); strings.Contains(e, "Bank") || !strings.Contains(e, `"Shopping"`) {
		t.Fatalf("7 is %s", e)
	}
	if e := string(d.Entry(d.Numbers()[1])); !strings.Contains(e, `"name":"Bank"`) {
		t.Fatalf("the new one is %s", e)
	}
}
