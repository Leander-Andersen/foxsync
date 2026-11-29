// Package uihash fingerprints a directory tree (names and contents) so that the committed copy of
// the built GUI can be checked against the sources it was built from.
package uihash

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Tree hashes every regular file under root that include accepts (slash-separated relative path).
func Tree(root string, include func(rel string) bool) (string, error) {
	var rels []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if include(rel) && d.Type().IsRegular() {
			rels = append(rels, rel)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(rels)
	h := sha256.New()
	for _, rel := range rels {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256(b)
		fmt.Fprintf(h, "%s\x00%s\n", rel, hex.EncodeToString(sum[:]))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// SourceFile says whether a path below ui/ is an input of the build.
func SourceFile(rel string) bool {
	if strings.HasPrefix(rel, "node_modules/") || strings.HasPrefix(rel, "dist/") || strings.HasPrefix(rel, "tests/") {
		return false
	}
	switch rel {
	case "index.html", "package.json", "package-lock.json", "tsconfig.json", "vite.config.ts":
		return true
	}
	return strings.HasPrefix(rel, "src/") || strings.HasPrefix(rel, "public/")
}

// All accepts every file (the built output).
func All(string) bool { return true }
