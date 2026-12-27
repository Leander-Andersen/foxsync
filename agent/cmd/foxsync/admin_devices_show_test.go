package main

import (
	"encoding/json"
	"strings"
	"testing"

	"foxsync/internal/api"
)

// Who blocked and since when is printed also without a reason, and a block that refuses nobody says so.
func TestShowBlockedComputer(t *testing.T) {
	var d api.AdminDeviceDetail
	if err := json.Unmarshal([]byte(`{"id":"X","name":"DESKTOP","blocked":true,"block":{"at":86400000,"by":"admin@example.org","reason":null,"stale":true}}`), &d); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	showAdminDevice(&out, &d)
	for _, want := range []string{"by admin@example.org on 1970-01-02", "refuses nobody now"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}
