package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"foxsync/internal/api"
	"foxsync/internal/state"
)

// Not a test of its own: scripts/e2e-otheraddons.sh runs it to print the head manifests of the device under FOXSYNC_HOME,
// with what differs between two otherwise equal runs (ids, times) taken out and chunk ids replaced by content hashes.
func TestE2EDumpHeads(t *testing.T) {
	out := os.Getenv("FOXSYNC_E2E_DUMP")
	if out == "" {
		t.Skip("used by scripts/e2e-otheraddons.sh")
	}
	ctx := context.Background()
	st, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	e, err := Open(ctx, st, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	lid := e.Cfg.Mappings[0].LogicalID
	se, err := e.scoped(ctx, lid)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	for _, layer := range []string{"common", "firefox"} {
		head, err := se.API.Head(ctx, lid, layer)
		if err != nil {
			t.Fatal(err)
		}
		_, raw, _, err := se.LoadHeadManifest(ctx, lid, layer, head)
		if err != nil {
			t.Fatal(err)
		}
		var doc any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		b, _ := json.MarshalIndent(normaliseDump(ctx, t, se, doc), "", " ")
		fmt.Fprintf(&buf, "== %s\n%s\n", layer, b)
	}
	if err := os.WriteFile(out, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func normaliseDump(ctx context.Context, t *testing.T, e *Engine, v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if _, number := val.(float64); number && strings.Contains(k, ":") { // when a setting last changed
				x[k] = "time"
				continue
			}
			switch k {
			case "created_at", "parent", "profile_id", "mtime", "changed_at", "at", "kept_at", "other_at", "snapshot", "id", "device", "by":
				if _, ok := val.(map[string]any); !ok {
					delete(x, k)
					continue
				}
			}
			x[k] = normaliseDump(ctx, t, e, val)
		}
	case []any:
		for i := range x {
			x[i] = normaliseDump(ctx, t, e, x[i])
		}
	case string:
		if api.ValidBlobID(x) {
			b, err := e.blob(ctx, x)
			if err != nil {
				return "unreadable"
			}
			return fmt.Sprintf("sha256:%x", sha256.Sum256(b))[:24]
		}
	}
	return v
}
