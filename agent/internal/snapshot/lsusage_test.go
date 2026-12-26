package snapshot

import "testing"

// A usage number Firefox rewrote over unchanged localStorage data is nothing to upload.
func TestLocalStorageUsageAloneIsNoChange(t *testing.T) {
	entry := func(id string) FileEntry { return FileEntry{Size: 1, Chunks: []string{id}} }
	man := func(data, usage string) *Manifest {
		return &Manifest{Extensions: map[string]*ExtRecord{"x@y": {Storage: map[string]FileEntry{"|ls/data.sqlite": entry(data), "|ls/usage": entry(usage)}}}}
	}
	for data, want := range map[string]string{"d0": "u0", "d1": "u1"} {
		m := man(data, "u1")
		m.Stabilise(man("d0", "u0"))
		if got := m.Extensions["x@y"].Storage["|ls/usage"].Chunks[0]; got != want {
			t.Errorf("data %s: usage %s, want %s", data, got, want)
		}
	}
}
