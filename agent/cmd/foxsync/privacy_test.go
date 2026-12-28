package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foxsync/internal/api"
)

type fakePrivacy struct {
	seen  *int
	posts int
}

func (f *fakePrivacy) Privacy(context.Context) (*api.Privacy, error) {
	return &api.Privacy{Version: 2, Seen: f.seen, URL: "https://example.org/privacy"}, nil
}

func (f *fakePrivacy) PrivacySeen(ctx context.Context, v int) (*api.Privacy, error) {
	f.posts++
	f.seen = &v
	return f.Privacy(ctx)
}

func TestPrivacyQuestion(t *testing.T) {
	ctx := context.Background()
	for answer, posts := range map[string]int{"y\n": 1, "Y\n": 1, "\n": 0, "1\n": 0, "": 0} {
		f := &fakePrivacy{}
		var out strings.Builder
		if err := privacyQuestion(ctx, f, strings.NewReader(answer), &out); err != nil || f.posts != posts {
			t.Errorf("answer %q: posts=%d err=%v", answer, f.posts, err)
		}
		if !strings.Contains(out.String(), "https://example.org/privacy") || strings.Contains(strings.ToLower(out.String()), "consent") {
			t.Errorf("answer %q: %s", answer, out.String())
		}
	}
	// read already: not asked; an older version: asked again
	two, one := 2, 1
	var out strings.Builder
	_ = privacyQuestion(ctx, &fakePrivacy{seen: &two}, strings.NewReader("y\n"), &out)
	if out.Len() != 0 {
		t.Error(out.String())
	}
	f := &fakePrivacy{seen: &one}
	_ = privacyQuestion(ctx, f, strings.NewReader("y\n"), &out)
	if f.posts != 1 {
		t.Error("a new version is not asked about")
	}
	// the next line of input stays for whatever reads next
	in := strings.NewReader("y\n2\n")
	_ = privacyQuestion(ctx, &fakePrivacy{}, in, &out)
	if in.Len() != 2 {
		t.Error("read too much", in.Len())
	}
}

func TestExportDoesNotOverwrite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "data.json")
	if err := writeNewFile(p, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := writeNewFile(p, []byte("x")); err == nil {
		t.Fatal("overwrote a file")
	}
	if b, _ := os.ReadFile(p); string(b) != "{}" {
		t.Fatal(string(b))
	}
}
