// Command uihash records the fingerprints that TestEmbeddedUIIsFresh checks:
//
//	uihash <ui source dir> <embedded dist dir> <out dir>
//
// It writes ui-src.sha256 and dist.sha256 into the out dir. `make ui` runs it.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"foxsync/internal/uiassets/uihash"
)

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: uihash <ui dir> <dist dir> <out dir>")
		os.Exit(2)
	}
	src, err := uihash.Tree(os.Args[1], uihash.SourceFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	dist, err := uihash.Tree(os.Args[2], uihash.All)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for name, v := range map[string]string{"ui-src.sha256": src, "dist.sha256": dist} {
		if err := os.WriteFile(filepath.Join(os.Args[3], name), []byte(v+"\n"), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	fmt.Println("ui sources", src[:12], "dist", dist[:12])
}
