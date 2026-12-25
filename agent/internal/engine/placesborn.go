package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"foxsync/internal/policy"
	"foxsync/internal/snapshot"
	"foxsync/internal/state"
)

const (
	placesKey    = "f:places.sqlite"
	bookmarksKey = "bookmarks"
)

// placesStartedOver looks whether the browser began a new places.sqlite since the last sync: it does so when it finds the
// old one damaged, or missing. The new one is empty, and nobody deleted what it lacks (DESIGN section 86). Nothing of the
// history and the bookmarks then counts as received, so both are merged as in a first transfer and come back.
// The date of the bookmark root is when the database was made, and stays for as long as it lives.
func (e *Engine) placesStartedOver(ctx context.Context, m state.Mapping, st *snapshot.Staged) error {
	if e.readOnly || isChromium(m) || st.StillOut(placesKey) || e.freshMapping(m).BookmarksPending {
		return nil
	}
	base, err := e.St.Base(m.Key(), m.Family)
	if err != nil || base == "" {
		return err
	}
	born := ""
	if st.Bookmarks != nil {
		if at := st.Bookmarks.Nodes["root________"].Added; at > 0 {
			born = strconv.FormatInt(at, 10)
		}
	}
	if known, err := e.St.PlacesBorn(m.Key()); err != nil || born != "" && born == known {
		return err
	}
	over := false
	if _, has := st.Files["places.sqlite"]; !has {
		had, err := e.received(m, m.Family)
		if _, waits := had.parts[placesKey]; err != nil || waits || had.unknown {
			return err // an apply left it out; that is on record already
		}
		man, _ := e.loadFolded(m, m.Family, base)
		if man == nil {
			if man, err = e.syncedBefore(ctx, m, m.Family); err != nil || man == nil {
				return err
			}
		}
		_, over = man.Files["places.sqlite"]
	} else if born == "" {
		return nil
	} else if s, err := e.API.GetSnapshot(ctx, base); err == nil {
		// one that foxsync put there, from another computer, is older than the snapshot it came in
		over = st.Bookmarks.Nodes["root________"].Added/1000 > s.CreatedAt
	} else if !IsLostBase(err) {
		return err
	}
	if over {
		e.warnf("the browser started a new history and bookmarks database in %s (the old one was damaged or removed): what is missing in it is not deleted anywhere, it is put back from the synced profile", m.Path)
		for layer, key := range map[string]string{m.Family: placesKey, policy.Common: bookmarksKey} {
			had, err := e.received(m, layer)
			if err != nil {
				return err
			}
			if had.unknown {
				continue
			}
			if had.parts == nil {
				had.parts = map[string]json.RawMessage{}
			}
			had.parts[key] = snapshot.NoEntry
			if err := e.setReceived(m, layer, had.parts); err != nil {
				return fmt.Errorf("remember that the history started over: %w", err)
			}
		}
	}
	if born == "" {
		return nil
	}
	return e.St.SetPlacesBorn(m.Key(), born)
}
