package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"foxsync/internal/merge"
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
	// The state is gone although this computer has synced before (reinstall, unlink and relink) and a value is the
	// loser of a conflict the base lists: the file times say nothing about when it was chosen (the browser rewrites
	// prefs.js all the time), and such a value dated "now" would beat a decision made since. It was in use when this
	// computer last synced, so that is the latest date it gets.
	var latest int64
	if !existed && base.CreatedAt > 0 && base.CreatedAt < now {
		latest = base.CreatedAt
	}
	var listed []snapshot.ConflictEntry
	if latest > 0 && e.API != nil {
		// the losers the server's head lists (best effort: without an answer nothing is capped)
		listed = e.headListed(m.LogicalID, layer)
	}
	listed = append(append(listed, man.Conflicts...), man.Decided...)
	// A change is dated by the last write of the file it lives in at the moment this computer first sees it with that
	// content (never later than now): the push may come much later than the edit, and the browser's later rewrites of
	// the same content do not count because the content hash decides whether a stamp is renewed.
	mt := func(rel string) int64 {
		if fi, err := os.Stat(filepath.Join(m.Path, rel)); err == nil && fi.ModTime().Unix() < now {
			return fi.ModTime().Unix()
		}
		return now
	}
	prefsFile := "prefs.js"
	if isChromium(m) {
		prefsFile = "Preferences"
	}
	prT, exT := mt(prefsFile), mt("extensions.json")
	out := map[string]int64{}
	dirty := false
	seen := map[string]bool{}
	observe := func(id string, val any, first int64) {
		if latest > 0 && first > latest && (listedLoser(listed, id, val)) {
			first = latest
		}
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
	// an add-on's date follows its settings (the entry without the dates every computer writes for itself), not its
	// file's mtime or its stored data
	for id, r := range man.Extensions {
		if br, ok := base.Extensions[id]; !ok || !jsonSame(extSettings(br), extSettings(r)) {
			observe("extension:"+id, extSettings(r), exT)
		}
	}
	if man.Look != nil && !man.Look.Same(base.Look) {
		c := man.Look.Copy()
		c.From = ""
		observe("look", c, max(prT, exT))
	}
	// A value that still equals the base keeps the date it was given when it was changed (the base carries it): the
	// date must not vanish on this computer's next unrelated push, or the other side's newer push stamp would win.
	for k, at := range base.ChangedAt {
		if _, has := out[k]; has {
			continue
		}
		switch {
		case strings.HasPrefix(k, "pref:"):
			if _, ok := man.Prefs[strings.TrimPrefix(k, "pref:")]; !ok {
				continue
			}
		case strings.HasPrefix(k, "extension:"):
			if man.Extensions[strings.TrimPrefix(k, "extension:")] == nil {
				continue
			}
		case k == "look":
			if man.Look == nil {
				continue
			}
		default:
			continue
		}
		out[k] = at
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

// extSettings is the add-on's extensions.json entry without the fields only dates of installing and updating.
func extSettings(r *snapshot.ExtRecord) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	if r == nil {
		return out
	}
	for k, v := range r.Entry {
		if !merge.IsExtNoise(k) {
			out[k] = v
		}
	}
	return out
}

func jsonSame(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// headListed returns the entries (open and decided) the server's head of a layer lists, or nil when it cannot be read.
func (e *Engine) headListed(lid, layer string) []snapshot.ConflictEntry {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	head, err := e.API.Head(ctx, lid, layer)
	if err != nil || head == "" {
		return nil
	}
	_, _, hm, err := e.LoadHeadManifest(ctx, lid, layer, head)
	if err != nil {
		return nil
	}
	return append(append([]snapshot.ConflictEntry(nil), hm.Conflicts...), hm.Decided...)
}

// listedLoser says whether the observed value (change-time id "pref:<name>", "look" or "extension:<id>") is the loser of
// an entry in listed. An add-on counts when any field of its settings is a listed loser (entries are per field:
// kind "extension", key "extension:<id>#<field>").
func listedLoser(listed []snapshot.ConflictEntry, id string, val any) bool {
	switch {
	case id == "look":
		return merge.IsListedLoser(listed, "look", "look", val)
	case strings.HasPrefix(id, "pref:"):
		return merge.IsListedLoser(listed, "pref", strings.TrimPrefix(id, "pref:"), val)
	case strings.HasPrefix(id, "extension:"):
		fields, _ := val.(map[string]json.RawMessage)
		for k, v := range fields {
			if merge.IsListedLoser(listed, "extension", id+"#"+k, v) {
				return true
			}
		}
	}
	return false
}
