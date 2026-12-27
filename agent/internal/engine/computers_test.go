package engine

import (
	"strings"
	"testing"
)

func TestComputerName(t *testing.T) {
	if n, err := ComputerName("  Laptop "); err != nil || n != "Laptop" {
		t.Fatalf("%q %v", n, err)
	}
	for _, bad := range []string{"", "   ", "a\nb", strings.Repeat("x", 65)} {
		if _, err := ComputerName(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	if _, err := ComputerName(strings.Repeat("ø", 64)); err != nil {
		t.Errorf("64 letters outside ASCII: %v", err)
	}
}
