// Package textsafe makes strings that came from the server (profile and device names, codes,
// messages) safe to print on a terminal or to show in a notification.
package textsafe

import (
	"io"
	"strings"
	"unicode/utf8"
)

// bad says whether a rune must never reach a terminal: C0 controls (except those in keep), DEL,
// C1 controls (U+009B is CSI on terminals that honour 8-bit controls), and the bidi controls.
func bad(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f:
		return true
	case r == 0x061c, r == 0x200e, r == 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true
	case r == 0x2028, r == 0x2029, r == 0xfeff:
		return true
	}
	return false
}

// Clean replaces every control and bidi character (newlines and tabs too, so a value stays on its
// own line) with a space, and invalid UTF-8 with U+FFFD.
func Clean(s string) string {
	if !strings.ContainsFunc(s, bad) && utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if bad(r) {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Cut returns the start of s: at most max bytes, ending on a whole character. For text shortened for people; the
// caller adds its own ellipsis.
func Cut(s string, max int) string {
	if len(s) <= max {
		return s
	}
	n := max
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Markup makes s plain text for a notification body that the desktop may parse as markup.
func Markup(s string) string {
	s = Clean(s)
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// Writer drops everything dangerous from a terminal stream: every control and bidi character except
// newline and tab (so ESC sequences and carriage-return overwrites cannot happen).
type Writer struct {
	W     io.Writer
	carry []byte // an incomplete UTF-8 sequence at the end of the previous write
}

func (w *Writer) Write(p []byte) (int, error) {
	buf := append(w.carry, p...)
	w.carry = nil
	if n := incompleteTail(buf); n > 0 {
		w.carry = append([]byte(nil), buf[len(buf)-n:]...)
		buf = buf[:len(buf)-n]
	}
	out := make([]byte, 0, len(buf))
	for i := 0; i < len(buf); {
		r, size := utf8.DecodeRune(buf[i:])
		if r == utf8.RuneError && size == 1 {
			out = append(out, "�"...)
		} else if r == '\n' || r == '\t' || !bad(r) {
			out = append(out, buf[i:i+size]...)
		}
		i += size
	}
	if _, err := w.W.Write(out); err != nil {
		return 0, err
	}
	return len(p), nil
}

// incompleteTail returns the length of a partial multi-byte sequence at the end of b.
func incompleteTail(b []byte) int {
	for n := 1; n <= 3 && n <= len(b); n++ {
		c := b[len(b)-n]
		if c&0xC0 == 0x80 {
			continue
		}
		if c >= 0xC0 && !utf8.FullRune(b[len(b)-n:]) {
			return n
		}
		return 0
	}
	return 0
}
