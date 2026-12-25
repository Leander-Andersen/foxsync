package notify

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
	"unsafe"
)

func text(u []uint16) string {
	for i, c := range u {
		if c == 0 {
			return string(utf16.Decode(u[:i]))
		}
	}
	return "not terminated"
}

func TestNotifyIconDataLayout(t *testing.T) {
	if strconv.IntSize != 64 {
		t.Skip("64-bit layout")
	}
	var d notifyIconData
	for _, c := range []struct {
		name      string
		got, want uintptr
	}{
		{"size", unsafe.Sizeof(d), 976},
		{"hWnd", unsafe.Offsetof(d.Wnd), 8},
		{"hIcon", unsafe.Offsetof(d.Icon), 32},
		{"szTip", unsafe.Offsetof(d.Tip), 40},
		{"szInfo", unsafe.Offsetof(d.Info), 304},
		{"szInfoTitle", unsafe.Offsetof(d.InfoTitle), 820},
		{"dwInfoFlags", unsafe.Offsetof(d.InfoFlags), 948},
		{"hBalloonIcon", unsafe.Offsetof(d.BalloonIcon), 968},
	} {
		if c.got != c.want {
			t.Errorf("%s: %d, want %d", c.name, c.got, c.want)
		}
	}
}

func TestSetText(t *testing.T) {
	const fox = "🦊" // two UTF-16 units
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"abc", "abc"},
		{strings.Repeat("a", 7), strings.Repeat("a", 7)}, // exactly fits
		{strings.Repeat("a", 8), strings.Repeat("a", 6) + "…"},
		{"aaaaa" + fox, "aaaaa" + fox},
		{"aaaaa" + fox + "a", "aaaaa…"}, // the pair would be split
		{"aaaa" + fox + "aa", "aaaa" + fox + "…"},
	} {
		buf := [8]uint16{1, 1, 1, 1, 1, 1, 1, 1}
		setText(buf[:], c.in)
		if got := text(buf[:]); got != c.want {
			t.Errorf("%q: %q, want %q", c.in, got, c.want)
		}
	}
}

func TestIconData(t *testing.T) {
	d := newIconData(1, 2, 3, 4)
	b := d.withBalloon(strings.Repeat("t", 100), strings.Repeat("b", 400), 5)
	if d.Flags&nifInfo != 0 || b.Flags&nifInfo == 0 || b.InfoFlags != niifUser|niifLargeIcon || b.BalloonIcon != 5 {
		t.Fatalf("flags: %#x %#x %#x", d.Flags, b.Flags, b.InfoFlags)
	}
	if text(b.Tip[:]) != "foxsync" || len(text(b.InfoTitle[:])) != 62+len("…") || len(text(b.Info[:])) != 254+len("…") {
		t.Fatalf("texts: %q %q %q", text(b.Tip[:]), text(b.InfoTitle[:]), text(b.Info[:]))
	}
}

func TestBalloonText(t *testing.T) {
	for _, c := range []struct{ summary, body, wantSummary, wantBody string }{
		{"a\x00b\nc", "one\r\ntwo\x00", "a b c", "one\ntwo "},
		{"title", "", "", "title"}, // Windows shows nothing with an empty body
		{"", " ", "", "foxsync"},
	} {
		if s, b := balloonText(c.summary, c.body); s != c.wantSummary || b != c.wantBody {
			t.Errorf("%q %q: %q %q", c.summary, c.body, s, b)
		}
	}
}
