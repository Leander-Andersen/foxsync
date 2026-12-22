package snapshot

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"foxsync/internal/fsutil"
)

func moveDB(t *testing.T, path string, stmts ...string) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(path, nil))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

func moveFile(t *testing.T, path string, b []byte) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func meta(origin, suffix string) []byte {
	b := []byte("12345678901234567")
	for _, s := range []string{suffix, "example.org" + suffix, origin + suffix} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
		b = append(b, s...)
	}
	return append(b, 0, 1, 2)
}

// movable makes a profile where the data of every container is tagged with its name.
func movable(t *testing.T, nums map[int]string) string {
	t.Helper()
	p := t.TempDir()
	moveDB(t, filepath.Join(p, "cookies.sqlite"), `PRAGMA journal_mode=WAL`, `CREATE TABLE moz_cookies (id INTEGER PRIMARY KEY, originAttributes TEXT, name TEXT, value TEXT, host TEXT, path TEXT, UNIQUE(name,host,path,originAttributes))`)
	moveDB(t, filepath.Join(p, "permissions.sqlite"), `CREATE TABLE moz_perms (id INTEGER PRIMARY KEY, origin TEXT, type TEXT)`)
	moveDB(t, filepath.Join(p, "webappsstore.sqlite"), `CREATE TABLE webappsstore2 (originAttributes TEXT, originKey TEXT, scope TEXT, key TEXT, value TEXT)`)
	moveDB(t, filepath.Join(p, "places.sqlite"), `CREATE TABLE moz_historyvisits (id INTEGER PRIMARY KEY, userContextId INTEGER, note TEXT)`)
	moveDB(t, filepath.Join(p, "storage.sqlite"), `CREATE TABLE cache (valid INTEGER, build_id TEXT)`, `INSERT INTO cache VALUES (1,'x')`)
	workers := "12\n"
	var tabs []string
	for n, name := range nums {
		sfx := fmt.Sprintf("^userContextId=%d", n)
		for _, attr := range []string{sfx, sfx + "&partitionKey=%28https%2Cexample.org%29"} {
			moveDB(t, filepath.Join(p, "cookies.sqlite"), fmt.Sprintf(`INSERT INTO moz_cookies (originAttributes,name,value,host,path) VALUES ('%s','c','%s','example.org','/')`, strings.ReplaceAll(attr, "'", ""), name))
		}
		moveDB(t, filepath.Join(p, "permissions.sqlite"), fmt.Sprintf(`INSERT INTO moz_perms (origin,type) VALUES ('https://example.org%s','%s')`, sfx, name))
		moveDB(t, filepath.Join(p, "webappsstore.sqlite"), fmt.Sprintf(`INSERT INTO webappsstore2 VALUES ('%s','k','s','k','%s')`, sfx, name))
		moveDB(t, filepath.Join(p, "places.sqlite"), fmt.Sprintf(`INSERT INTO moz_historyvisits (userContextId,note) VALUES (%d,'%s')`, n, name))
		origin := "https://example.org"
		dir := filepath.Join(p, "storage", "default", "https+++example.org"+sfx)
		moveFile(t, filepath.Join(dir, ".metadata-v2"), meta(origin, sfx))
		moveDB(t, filepath.Join(dir, "idb", "1.sqlite"), `PRAGMA journal_mode=WAL`, `CREATE TABLE database (name TEXT PRIMARY KEY, origin TEXT) WITHOUT ROWID`, fmt.Sprintf(`INSERT INTO database VALUES ('site','%s%s')`, origin, sfx), `CREATE TABLE tag (v TEXT)`, fmt.Sprintf(`INSERT INTO tag VALUES ('%s')`, name))
		moveDB(t, filepath.Join(dir, "ls", "data.sqlite"), `CREATE TABLE database (origin TEXT)`, fmt.Sprintf(`INSERT INTO database VALUES ('%s%s')`, origin, sfx))
		moveDB(t, filepath.Join(dir, "cache", "caches.sqlite"), `CREATE TABLE entries (response_principal_info TEXT)`, fmt.Sprintf(`INSERT INTO entries VALUES ('%s/%s')`, origin, sfx))
		moveFile(t, filepath.Join(dir, "idb", "1.files", "1"), []byte(name))
		moveFile(t, filepath.Join(dir, "fs", "metadata.sqlite"), []byte("private file system of "+name))
		workers += sfx + "\n" + origin + "/\n" + name + "\n#\n"
		tabs = append(tabs, fmt.Sprintf(`{"userContextId":%d,"title":"%s","p_base64":"eyJzIjoiXnVzZXJDb250ZXh0SWQ9%s"}`, n, name, ""))
	}
	moveFile(t, filepath.Join(p, "serviceworker.txt"), []byte(workers))
	moveFile(t, filepath.Join(p, "sessionstore.jsonlz4"), mozLz4Encode([]byte(`{"tabs":[`+strings.Join(tabs, ",")+`],"cookies":[{"originAttributes":{"userContextId":6},"v":"`+nums[6]+`"}]}`)))
	moveFile(t, filepath.Join(p, "containers.json"), []byte("old"))
	return p
}

func scan(t *testing.T, path, q string) (out []string) {
	t.Helper()
	db, err := sql.Open("sqlite", fsutil.SQLiteURI(path, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(q)
	if err != nil {
		t.Fatalf("%s %s: %v", path, q, err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

// contents is every piece of data with the number it is under.
func contents(t *testing.T, p string) string {
	t.Helper()
	var out []string
	add := func(what string, v ...string) { out = append(out, what+" "+strings.Join(v, ",")) }
	add("cookies", scan(t, filepath.Join(p, "cookies.sqlite"), `SELECT originAttributes||'='||value FROM moz_cookies`)...)
	add("perms", scan(t, filepath.Join(p, "permissions.sqlite"), `SELECT origin||'='||type FROM moz_perms`)...)
	add("appsstore", scan(t, filepath.Join(p, "webappsstore.sqlite"), `SELECT originAttributes||'='||value FROM webappsstore2`)...)
	add("visits", scan(t, filepath.Join(p, "places.sqlite"), `SELECT userContextId||'='||note FROM moz_historyvisits`)...)
	dirs, _ := os.ReadDir(filepath.Join(p, "storage", "default"))
	for _, d := range dirs {
		dir := filepath.Join(p, "storage", "default", d.Name())
		b, _ := os.ReadFile(filepath.Join(dir, "idb", "1.files", "1"))
		m, _ := os.ReadFile(filepath.Join(dir, ".metadata-v2"))
		_, fsErr := os.Stat(filepath.Join(dir, "fs"))
		add("dir "+d.Name(), string(b), string(m[17:]), fmt.Sprint(errors.Is(fsErr, fs.ErrNotExist)))
		add("idb", scan(t, filepath.Join(dir, "idb", "1.sqlite"), `SELECT origin||'='||v FROM database, tag`)...)
		add("ls", scan(t, filepath.Join(dir, "ls", "data.sqlite"), `SELECT origin FROM database`)...)
		add("cache", scan(t, filepath.Join(dir, "cache", "caches.sqlite"), `SELECT response_principal_info FROM entries`)...)
	}
	w, _ := os.ReadFile(filepath.Join(p, "serviceworker.txt"))
	blocks := strings.Split(strings.TrimPrefix(string(w), "12\n"), "#\n")
	slices.Sort(blocks)
	add("workers", blocks...)
	s, err := os.ReadFile(filepath.Join(p, "sessionstore.jsonlz4"))
	if err == nil {
		s, err = mozLz4Decode(s)
	}
	if err != nil {
		t.Fatal(err)
	}
	add("session", string(s))
	c, _ := os.ReadFile(filepath.Join(p, "containers.json"))
	add("containers", string(c))
	return strings.Join(out, "\n")
}

func tree(t *testing.T, p string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			out[path] = "dir"
			return nil
		}
		b, err := os.ReadFile(path)
		out[path] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func checkMoved(t *testing.T, p string, want map[int]string) {
	t.Helper()
	got := contents(t, p)
	for n, name := range want {
		sfx := fmt.Sprintf("^userContextId=%d", n)
		for _, line := range []string{sfx + "=" + name, sfx + "&partitionKey=%28https%2Cexample.org%29=" + name, "https://example.org" + sfx + "=" + name,
			fmt.Sprintf("%d=%s", n, name), "dir https+++example.org" + sfx + " " + name, sfx + "\nhttps://example.org/\n" + name,
			fmt.Sprintf(`"title":"%s","userContextId":%d`, name, n), "https://example.org/" + sfx} {
			if strings.HasPrefix(line, `"title"`) {
				line = fmt.Sprintf(`"title":"%s","userContextId":%d}`, name, n)
			}
			if !strings.Contains(got, line) {
				t.Errorf("missing %q in\n%s", line, got)
				return
			}
		}
	}
}

func TestContainerMove(t *testing.T) {
	for name, c := range map[string]struct {
		have, want map[int]string
		ren        map[int64]int64
	}{
		"chain": {map[int]string{6: "Work", 7: "Shop", 60: "Bank"}, map[int]string{7: "Work", 8: "Shop", 60: "Bank"}, map[int64]int64{6: 7, 7: 8}},
		"swap":  {map[int]string{6: "Work", 7: "Shop"}, map[int]string{7: "Work", 6: "Shop"}, map[int64]int64{6: 7, 7: 6}},
		// what a container that is gone left under the new number gives way
		"left-over": {map[int]string{6: "Work", 7: "Gone"}, map[int]string{7: "Work"}, map[int64]int64{6: 7}},
	} {
		t.Run(name, func(t *testing.T) {
			p, arch := movable(t, c.have), filepath.Join(t.TempDir(), "kept")
			done := 0
			if err := MoveContainers(ContainerMove{Profile: p, Renumber: c.ren, Containers: []byte("new"), Archive: arch}, func() error { done++; return nil }); err != nil {
				t.Fatal(err)
			}
			checkMoved(t, p, c.want)
			got := contents(t, p)
			if done != 1 || !strings.Contains(got, "containers new") || strings.Contains(got, "=Gone,") && !strings.Contains(got, "visits 7=Gone") || strings.Contains(got, "userContextId=7=Gone") || strings.Contains(got, "userContextId=7 Gone") {
				t.Errorf("done %d:\n%s", done, got)
			}
			if strings.Contains(got, "true\n") == false || ContainerMovePending(p) {
				t.Errorf("fs left out? pending? %v\n%s", ContainerMovePending(p), got)
			}
			if _, err := os.Stat(filepath.Join(p, ContainerMoveDir)); err == nil {
				t.Error("the work folder is still there")
			}
			b, err := os.ReadFile(filepath.Join(arch, "storage", "default", "https+++example.org^userContextId=6", "fs", "metadata.sqlite"))
			if err != nil || string(b) != "private file system of Work" {
				t.Errorf("the original private file system is not kept: %v %q", err, b)
			}
			if fi, err := os.Stat(filepath.Join(arch, "cookies.sqlite")); err != nil || fi.Mode().Perm()&0o077 != 0 {
				t.Errorf("kept cookies: %v", err)
			}
		})
	}
}

// Stopped before any step that changes something, the move is either not begun or finished by the next run.
func TestContainerMoveStoppedAnywhere(t *testing.T) {
	defer func() { moveStop = func(string) error { return nil } }()
	have, want := map[int]string{6: "Work", 7: "Shop"}, map[int]string{7: "Work", 8: "Shop"}
	ren := map[int64]int64{6: 7, 7: 8}
	for stop := 1; ; stop++ {
		p, arch := movable(t, have), filepath.Join(t.TempDir(), "kept")
		before := tree(t, p)
		n, hit := 0, ""
		moveStop = func(what string) error {
			if n++; n == stop {
				hit = what
				return errors.New("power cut")
			}
			return nil
		}
		done := func() error { return nil }
		err := MoveContainers(ContainerMove{Profile: p, Renumber: ren, Containers: []byte("new"), Archive: arch}, done)
		moveStop = func(string) error { return nil }
		if hit == "" {
			if err != nil || stop < 10 {
				t.Fatalf("only %d steps: %v", stop, err)
			}
			return
		}
		if !ContainerMovePending(p) {
			if err == nil || hit != "journal" || !maps_equal(before, tree(t, p)) {
				t.Fatalf("stopped at %s without a journal, and files changed", hit)
			}
			continue
		}
		if err := FinishContainerMove(p, done); err != nil {
			t.Fatalf("stopped at %s: %v", hit, err)
		}
		checkMoved(t, p, want)
		if c, _ := os.ReadFile(filepath.Join(arch, "containers.json")); string(c) != "old" {
			t.Fatalf("stopped at %s: the originals are not kept", hit)
		}
		if t.Failed() {
			t.Fatalf("after stopping at step %d (%s)", stop, hit)
		}
	}
}

func maps_equal(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || !bytes.Equal([]byte(v), []byte(w)) {
			return false
		}
	}
	return true
}

func TestContainerMoveThatCannotBePreparedChangesNothing(t *testing.T) {
	for name, spoil := range map[string]func(p string){
		"unreadable cookies": func(p string) { moveFile(t, filepath.Join(p, "cookies.sqlite"), []byte("not a database")) },
		"unknown layout": func(p string) {
			moveDB(t, filepath.Join(p, "webappsstore.sqlite"), `ALTER TABLE webappsstore2 RENAME COLUMN originAttributes TO other`)
		},
		"unknown metadata": func(p string) {
			moveFile(t, filepath.Join(p, "storage", "default", "https+++example.org^userContextId=6", ".metadata-v2"), []byte("short"))
		},
		"unreadable session": func(p string) { moveFile(t, filepath.Join(p, "sessionstore.jsonlz4"), []byte("mozLz40\x00junkjunk")) },
	} {
		p := movable(t, map[int]string{6: "Work"})
		spoil(p)
		before := tree(t, p)
		err := MoveContainers(ContainerMove{Profile: p, Renumber: map[int64]int64{6: 7}, Containers: []byte("new"), Archive: filepath.Join(t.TempDir(), "k")}, nil)
		if err == nil || !maps_equal(before, tree(t, p)) {
			t.Errorf("%s: err %v, changed %v", name, err, !maps_equal(before, tree(t, p)))
		}
	}
}

func TestMozLz4(t *testing.T) {
	// "abcabcabcabc": 3 literals, a match of 9 at offset 3
	b := append([]byte(mozMagic), 12, 0, 0, 0, 0x35, 'a', 'b', 'c', 3, 0)
	if got, err := mozLz4Decode(b); err != nil || string(got) != "abcabcabcabc" {
		t.Errorf("%q %v", got, err)
	}
	long := bytes.Repeat([]byte("x"), 1000)
	if got, err := mozLz4Decode(mozLz4Encode(long)); err != nil || !bytes.Equal(got, long) {
		t.Error(err)
	}
}
