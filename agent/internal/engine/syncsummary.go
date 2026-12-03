package engine

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Summary describes both directions of one profile's sync in plain words. The CLI prints it as the lines
// "  uploaded: ..." and "  downloaded: ..." after the existing per-layer lines; the GUI and the tray reuse it.
type Summary struct {
	// Uploaded: what went to the server ("nothing changed", "common, waterfox", "not uploaded (conflict)").
	Uploaded string `json:"uploaded"`
	// Downloaded: what came from the server and what happened to it.
	Downloaded string `json:"downloaded"`
	// Kind: "error" | "conflict" | "uploaded" | "downloaded" | "both" | "nothing" | "deferred"
	Kind string `json:"kind"`
}

func familyTitle(f string) string {
	switch f {
	case "firefox":
		return "Firefox"
	case "waterfox":
		return "Waterfox"
	}
	return "the browser"
}

// Summary of a finished sync of one profile.
func (o SyncOutcome) Summary() Summary {
	var up, merged []string
	for _, r := range o.Pushed {
		switch r.Status {
		case StPushed:
			up = append(up, r.Layer)
		case StMerged:
			up = append(up, r.Layer)
			merged = append(merged, r.Layer)
		}
	}
	deferred := DeferredOf(o.Pushed)
	var s Summary
	switch {
	case o.Conflict != nil:
		s.Uploaded, s.Downloaded, s.Kind = "not uploaded (conflict: the server's copy changed)", "nothing applied (conflict)", "conflict"
		return s
	case o.Err != nil && len(up) == 0:
		s.Uploaded, s.Downloaded, s.Kind = "not completed (error)", "not completed (error)", "error"
		return s
	}
	if len(up) == 0 {
		s.Uploaded = "nothing changed"
	} else {
		s.Uploaded = strings.Join(up, ", ")
	}
	if len(deferred) > 0 {
		s.Uploaded += fmt.Sprintf("; %d file(s) deferred until the browser closes", len(deferred))
	}
	downloaded := len(o.Pulled) > 0 || len(merged) > 0
	switch {
	case o.Err != nil:
		s.Downloaded = "not completed (error)"
		s.Kind = "error"
		return s
	case o.Applied != nil:
		s.Downloaded = fmt.Sprintf("%s, applied (backup %s)", changeWords(o.Applied), filepath.Base(o.Applied.Backup))
	case downloaded:
		var applied *RestoreResult
		for _, r := range o.Pushed {
			if r.Applied != nil {
				applied = r.Applied
			}
		}
		if applied != nil {
			s.Downloaded = fmt.Sprintf("merged with the server, applied (backup %s)", filepath.Base(applied.Backup))
		} else {
			s.Downloaded = "will apply when " + familyTitle(o.Mapping.Family) + " closes"
		}
	default:
		s.Downloaded = "nothing new"
	}
	switch {
	case downloaded && len(up) > 0, o.Applied != nil && len(up) > 0:
		s.Kind = "both"
	case downloaded || o.Applied != nil:
		s.Kind = "downloaded"
	case len(up) > 0:
		s.Kind = "uploaded"
	case len(deferred) > 0:
		s.Kind = "deferred"
	default:
		s.Kind = "nothing"
	}
	return s
}

func changeWords(r *RestoreResult) string {
	n := 0
	if r.Apply != nil {
		n = r.Apply.Written + r.Apply.Deleted
		if b := r.Apply.Bookmarks; b != nil {
			n += b.Inserted + b.Updated + b.Deleted
		}
	}
	if n <= 0 {
		n = len(r.Applied)
		if n == 0 {
			return "changes"
		}
		return fmt.Sprintf("%d layer(s)", n)
	}
	return fmt.Sprintf("%d change(s)", n)
}
