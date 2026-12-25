package textsafe

import (
	"bytes"
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	in := "a\x1b[31mred\x1b]0;x\x07\u009b2J‮evil\r\nline"
	got := Clean(in)
	for _, r := range got {
		if bad(r) {
			t.Fatalf("control rune %U left in %q", r, got)
		}
	}
	if !strings.Contains(got, "red") || !strings.Contains(got, "evil") {
		t.Fatalf("text lost: %q", got)
	}
	if Clean("plain ünï") != "plain ünï" {
		t.Fatal("plain text changed")
	}
}

func TestMarkup(t *testing.T) {
	got := Markup(`<a href="https://evil/">Open</a> & <b>x</b>`)
	if strings.ContainsAny(got, "<>") || !strings.Contains(got, "&lt;a href") || !strings.Contains(got, "&amp;") {
		t.Fatalf("not escaped: %q", got)
	}
}

func TestWriter(t *testing.T) {
	var buf bytes.Buffer
	w := &Writer{W: &buf}
	// the C1 CSI (U+009B) is split across two writes
	_, _ = w.Write([]byte("name \x1b[2Jx\xc2"))
	_, _ = w.Write([]byte("\x9b2Jy\ttab\nok ‮\r\n"))
	got := buf.String()
	if strings.ContainsAny(got, "\x1b\r\u009b‮") {
		t.Fatalf("control left: %q", got)
	}
	if want := "name [2Jx2Jy\ttab\nok \n"; got != want {
		t.Fatalf("got %q", got)
	}
}

func TestCut(t *testing.T) {
	for _, c := range []struct {
		in   string
		max  int
		want string
	}{
		{"abc", 3, "abc"},
		{"abcd", 3, "abc"},
		{"aé", 2, "a"},
		{"ab🦊", 5, "ab"},
		{"ab🦊c", 6, "ab🦊"},
		{"é", 0, ""},
	} {
		if got := Cut(c.in, c.max); got != c.want {
			t.Errorf("Cut(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}
}
