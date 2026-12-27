//go:build foxsynctest

// This file is in test builds only (go build -tags foxsynctest, scripts/e2e-devices.sh): the machines the tests run on
// are containers, which have no hardware of their own. A release is built without the tag, so nothing in the
// environment can change what a released program reports.
package hwid

import (
	"fmt"
	"os"
	"strings"
)

func init() {
	madeUp = func() (Computer, bool) {
		spec := os.Getenv("FOXSYNC_TEST_HWID")
		if spec == "" || os.Getenv("FOXSYNC_TEST") != "1" {
			return Computer{}, false
		}
		return parseMadeUp(spec), true
	}
}

// parseMadeUp reads "kind=value;kind=value" ("virtual" alone: a virtual machine). The kinds are those of Kind; a disk
// and its identifier belong together when they are written "disk@name=" and "disk-id@name=".
func parseMadeUp(spec string) Computer {
	var c Computer
	for i, item := range strings.Split(spec, ";") {
		if item == "virtual" {
			c.Virtual = "virtual machine"
			continue
		}
		k, v, _ := strings.Cut(item, "=")
		k, where, _ := strings.Cut(k, "@")
		if where == "" {
			where = fmt.Sprintf("made up %d", i)
		}
		c.Readings = append(c.Readings, Reading{Kind: Kind(k), Where: where, Value: v})
	}
	return c
}
