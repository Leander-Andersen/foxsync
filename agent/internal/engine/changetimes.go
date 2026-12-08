package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

// changeTimes dates this computer's changes for the merge's "newest wins" (DESIGN section 50.4). Only values that
// differ from the synced base are dated, one entry per value ("pref:<name>", "extension:<id>", "look"). The date is
// when this computer first saw the value with its present content, remembered in state: a browser rewriting
// prefs.js or extensions.json on every start and close, or a restore that writes the synced state back, changes no
// content and so no date. A value that goes back to the base is forgotten.
func (e *Engine) changeTimes(m state.Mapping, layer string, man, base *snapshot.Manifest) map[string]int64 {
	if base == nil {
		return nil // no common base: everything is "new", the merge dates both sides by their stamps
	}
	tr, existed := e.St.LoadChangeTimes(m.Key())
	now := time.Now().Unix()
	// A change is dated by the last write of the file it lives in at the moment this computer first sees it with that
	// content (never later than now): the push may come much later than the edit, and the browser's later rewrites of
	// the same content do not count because the content hash decides whether a stamp is renewed.
	mt := func(rel string) int64 {
		if fi, err := os.Stat(filepath.Join(m.Path, rel)); err == nil && fi.ModTime().Unix() < now {
			return fi.ModTime().Unix()
		}
		return now
	}
	prT, exT := mt("prefs.js"), mt("extensions.json")
	out := map[string]int64{}
	dirty := false
	seen := map[string]bool{}
	observe := func(id string, val any, first int64) {
		raw, _ := json.Marshal(val)
		sum := sha256.Sum256(raw)
		h := hex.EncodeToString(sum[:8])
		id = layer + "|" + id
		seen[id] = true
		s, ok := tr[id]
		if !ok || s.Hash != h {
			s = state.ChangeStamp{Hash: h, At: first}
			tr[id] = s
			dirty = true
		}
		out[id[len(layer)+1:]] = s.At
	}
	for k, v := range man.Prefs {
		if bv, ok := base.Prefs[k]; !ok || !jsonSame(bv, v) {
			observe("pref:"+k, v, prT)
		}
	}
	for k := range base.Prefs {
		if _, ok := man.Prefs[k]; !ok {
			observe("pref:"+k, "\x00removed", prT)
		}
	}
	for id, r := range man.Extensions {
		if br, ok := base.Extensions[id]; !ok || !jsonSame(br, r) {
			observe("extension:"+id, r, exT)
		}
	}
	if man.Look != nil && !man.Look.Same(base.Look) {
		c := man.Look.Copy()
		c.From = ""
		observe("look", c, max(prT, exT))
	}
	for id := range tr { // back to the base (or gone): forget
		if len(id) > len(layer) && id[:len(layer)+1] == layer+"|" && !seen[id] {
			delete(tr, id)
			dirty = true
		}
	}
	if dirty || !existed {
		_ = e.St.SaveChangeTimes(m.Key(), tr)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func jsonSame(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
