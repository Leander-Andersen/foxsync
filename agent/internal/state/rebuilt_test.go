package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"foxsync/internal/paths"
)

func kvState(t *testing.T) *State {
	dir := t.TempDir()
	s := &State{Env: paths.Env{Home: dir, ConfigDir: filepath.Join(dir, "cfg"), DataDir: filepath.Join(dir, "data")}}
	if err := os.MkdirAll(s.Env.DataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return s
}

var damaged = map[string]string{"empty": "", "zeros": "\x00\x00\x00\x00\x00\x00\x00\x00", "cut short": `{"p/common": "01`}

func TestDamagedRebuiltMapReadsAsEmpty(t *testing.T) {
	s := kvState(t)
	for how, content := range damaged {
		for name := range rebuilt {
			if err := os.WriteFile(s.dataPath(name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			m, err := s.loadKV(name)
			if err != nil || len(m) != 0 {
				t.Fatalf("%s %s: %v %v", how, name, m, err)
			}
			if err := s.updateKV(name, func(m kv) { m["k"] = "v" }); err != nil {
				t.Fatalf("%s %s: %v", how, name, err)
			}
			if m, err = s.loadKV(name); err != nil || m["k"] != "v" {
				t.Fatalf("%s %s written again: %v %v", how, name, m, err)
			}
		}
	}
}

func TestDamagedOtherMapIsAnError(t *testing.T) {
	s := kvState(t)
	for how, content := range damaged {
		for _, name := range []string{"bases.json", "pulled.json"} {
			if err := os.WriteFile(s.dataPath(name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := s.loadKV(name); err == nil {
				t.Fatalf("%s %s read without an error", how, name)
			}
			if err := s.updateKV(name, func(m kv) { m["k"] = "v" }); err == nil {
				t.Fatalf("%s %s written over", how, name)
			}
			if b, _ := os.ReadFile(s.dataPath(name)); string(b) != content {
				t.Fatalf("%s %s changed: %q", how, name, b)
			}
		}
	}
}

func TestUpdateKVWithoutAChangeLeavesTheFile(t *testing.T) {
	s := kvState(t)
	for _, name := range []string{"bases.json", "times.json"} {
		set := func(v string) {
			t.Helper()
			if err := s.updateKV(name, func(m kv) { m["k"] = v }); err != nil {
				t.Fatal(err)
			}
		}
		set("v")
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(s.dataPath(name), old, old); err != nil {
			t.Fatal(err)
		}
		before, err := os.Stat(s.dataPath(name))
		if err != nil {
			t.Fatal(err)
		}
		set("v")
		after, err := os.Stat(s.dataPath(name))
		if err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
			t.Fatalf("%s was written again (%v)", name, err)
		}
		set("w")
		if after, err = os.Stat(s.dataPath(name)); err != nil || after.ModTime().Equal(before.ModTime()) {
			t.Fatalf("%s was not written (%v)", name, err)
		}
	}
}
