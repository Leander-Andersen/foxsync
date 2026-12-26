package notify

// The data of a Windows notification (NOTIFYICONDATAW). No Windows calls here, so it is tested on Linux.

import (
	"strings"
	"unicode/utf16"

	"foxsync/internal/textsafe"
)

const (
	appName = "foxsync"

	nifMessage = 0x01
	nifIcon    = 0x02
	nifTip     = 0x04
	nifInfo    = 0x10

	niifUser      = 0x04 // show hBalloonIcon
	niifLargeIcon = 0x20
)

// notifyIconData is NOTIFYICONDATAW of shell32 (976 bytes on 64-bit Windows). The handles are uintptr so that the
// layout is that of the platform it is built for.
type notifyIconData struct {
	Size            uint32
	Wnd             uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32 // union with uTimeout, ignored since Windows Vista
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GuidItem        [16]byte
	BalloonIcon     uintptr
}

// setText fills a fixed, NUL-terminated UTF-16 buffer. Text that does not fit is cut after a whole character (never
// between the two halves of a surrogate pair) and ends in an ellipsis.
func setText(dst []uint16, s string) {
	clear(dst)
	u := utf16.Encode([]rune(s))
	max := len(dst) - 1 // the terminating NUL
	if len(u) <= max {
		copy(dst, u)
		return
	}
	n := max - 1                                                     // room for the ellipsis
	if n > 0 && utf16.IsSurrogate(rune(u[n-1])) && u[n-1] < 0xdc00 { // a high surrogate without its low one
		n--
	}
	copy(dst, u[:n])
	dst[n] = '…'
}

// balloonText cleans the text: no control characters (a NUL would end it early), line breaks in the body are kept.
// Windows shows no notification at all for an empty body.
func balloonText(summary, body string) (string, string) {
	summary = textsafe.Clean(summary)
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	for i := range lines {
		lines[i] = textsafe.Clean(lines[i])
	}
	body = strings.Join(lines, "\n")
	if strings.TrimSpace(body) == "" {
		body, summary = summary, ""
	}
	if strings.TrimSpace(body) == "" {
		body = appName
	}
	return summary, body
}

// newIconData is what adds the temporary icon (NIM_ADD).
func newIconData(wnd uintptr, id, callback uint32, icon uintptr) notifyIconData {
	d := notifyIconData{Wnd: wnd, ID: id, Flags: nifMessage | nifIcon | nifTip, CallbackMessage: callback, Icon: icon}
	setText(d.Tip[:], appName)
	return d
}

// withBalloon is the same icon with a notification to show (NIM_MODIFY).
func (d notifyIconData) withBalloon(summary, body string, balloonIcon uintptr) notifyIconData {
	summary, body = balloonText(summary, body)
	d.Flags |= nifInfo
	setText(d.InfoTitle[:], summary)
	setText(d.Info[:], body)
	d.InfoFlags = niifUser | niifLargeIcon
	d.BalloonIcon = balloonIcon
	return d
}
