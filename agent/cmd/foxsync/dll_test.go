package main

import (
	"debug/pe"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The DLL search is narrowed before anything else runs; what is loaded before main (the import table) is kernel32.dll
// alone, which Windows never takes from the program's folder.
func TestWindowsProgramTakesNoDLLFromItsFolder(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == "main" {
			first := ""
			if e, ok := fn.Body.List[0].(*ast.ExprStmt); ok {
				if c, ok := e.X.(*ast.CallExpr); ok {
					if s, ok := c.Fun.(*ast.SelectorExpr); ok {
						first = s.Sel.Name
					}
				}
			}
			if first != "SystemDLLsOnly" {
				t.Error("main does not start with platform.SystemDLLsOnly()")
			}
		}
	}
	exe := filepath.Join(t.TempDir(), "foxsync.exe")
	cmd := exec.Command("go", "build", "-o", exe, ".")
	cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("cannot build for Windows here: %v %s", err, out)
	}
	p, err := pe.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	syms, err := p.ImportedSymbols()
	if err != nil || len(syms) == 0 {
		t.Fatal(err)
	}
	for _, s := range syms {
		if _, dll, _ := strings.Cut(s, ":"); !strings.EqualFold(dll, "kernel32.dll") {
			t.Error("imported before main:", s)
		}
	}
}
