//go:build windows

package setup

import (
	"context"
	"encoding/binary"
	"errors"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The setup window is a plain Windows dialog built in memory: it must work before a browser is opened, and without
// another dependency.

var (
	user32            = windows.NewLazySystemDLL("user32.dll")
	procDialogBox     = user32.NewProc("DialogBoxIndirectParamW")
	procEndDialog     = user32.NewProc("EndDialog")
	procSetItemText   = user32.NewProc("SetDlgItemTextW")
	procGetItemText   = user32.NewProc("GetDlgItemTextW")
	procGetItem       = user32.NewProc("GetDlgItem")
	procEnableWindow  = user32.NewProc("EnableWindow")
	procPostMessage   = user32.NewProc("PostMessageW")
	procFindWindow    = user32.NewProc("FindWindowW")
	procSetForeground = user32.NewProc("SetForegroundWindow")
	procShowWindow    = user32.NewProc("ShowWindow")
	procSendDlgItem   = user32.NewProc("SendDlgItemMessageW")
	procSend          = user32.NewProc("SendMessageW")

	gdi32            = windows.NewLazySystemDLL("gdi32.dll")
	procGetObject    = gdi32.NewProc("GetObjectW")
	procCreateFont   = gdi32.NewProc("CreateFontIndirectW")
	procDeleteObject = gdi32.NewProc("DeleteObject")
)

// The controls, by id (IDOK and IDCANCEL are Windows' own).
const (
	idInstall  = 1
	idCancel   = 2
	idHeading  = 100
	idLabel    = 101
	idAddress  = 102
	idNote     = 103
	idProgress = 104
	idOpen     = 105
	idDomain   = 106
)

const (
	wmClose      = 0x0010
	wmInitDialog = 0x0110
	wmCommand    = 0x0111
	wmSetFont    = 0x0030
	wmGetFont    = 0x0031
	dmSetDefID   = 0x0401
	wmProgress   = 0x8000 // a line of progress is waiting
	wmFinished   = 0x8001 // the installation ended
)

// Actions are what the buttons do.
type Actions struct {
	// Install puts foxsync into place from origin and opens it; log takes the progress lines.
	Install func(ctx context.Context, origin string, log func(string)) error
	// Open opens the installed foxsync.
	Open func() error
}

// windowShown is called when the window is there (tests drive it from outside).
var windowShown func(hwnd uintptr)

type dialog struct {
	w      Window
	a      Actions
	hwnd   uintptr
	mu     sync.Mutex
	line   string
	err    error
	origin string
	cancel context.CancelFunc
	done   chan struct{} // closed when the running installation ended
	over   bool          // nothing more to install: only Close
	font   uintptr       // the large one of the domain
}

// Show runs the window until it is closed. A second start brings the first window to the front instead.
func Show(w Window, a Actions) error {
	name, err := windows.UTF16PtrFromString(`Local\foxsync-setup-window`)
	if err != nil {
		return err
	}
	mutex, err := windows.CreateMutex(nil, false, name)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		toFront()
		_ = windows.CloseHandle(mutex)
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(mutex) }()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	d := &dialog{w: w, a: a}
	tmpl := template(w)
	r, _, e := procDialogBox.Call(0, uintptr(unsafe.Pointer(&tmpl[0])), 0, syscall.NewCallback(d.proc), 0)
	runtime.KeepAlive(tmpl)
	if d.font != 0 {
		_, _, _ = procDeleteObject.Call(d.font)
	}
	if d.done != nil { // let a cancelled download clean up after itself
		<-d.done
	}
	if int(r) == -1 {
		return e
	}
	return nil
}

func toFront() {
	class, _ := windows.UTF16PtrFromString("#32770") // the class of every dialog
	title, _ := windows.UTF16PtrFromString(WindowTitle)
	if h, _, _ := procFindWindow.Call(uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title))); h != 0 {
		const restore = 9
		_, _, _ = procShowWindow.Call(h, restore)
		_, _, _ = procSetForeground.Call(h)
	}
}

func (d *dialog) set(id int, text string) {
	p, err := windows.UTF16PtrFromString(text)
	if err == nil {
		_, _, _ = procSetItemText.Call(d.hwnd, uintptr(id), uintptr(unsafe.Pointer(p)))
	}
}

func (d *dialog) text(id int) string {
	buf := make([]uint16, 400)
	n, _, _ := procGetItemText.Call(d.hwnd, uintptr(id), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf[:n])
}

func (d *dialog) enable(id int, on bool) {
	h, _, _ := procGetItem.Call(d.hwnd, uintptr(id))
	var v uintptr
	if on {
		v = 1
	}
	_, _, _ = procEnableWindow.Call(h, v)
}

func (d *dialog) end() { _, _, _ = procEndDialog.Call(d.hwnd, 0) }

func (d *dialog) post(msg uintptr) { _, _, _ = procPostMessage.Call(d.hwnd, msg, 0, 0) }

func (d *dialog) busy(on bool) {
	d.enable(idInstall, !on)
	d.enable(idOpen, !on)
	if d.w.Editable {
		d.enable(idAddress, !on)
	}
}

func (d *dialog) install() {
	origin, problem := d.w.Server(d.text(idAddress))
	if problem != "" {
		d.set(idProgress, problem)
		return
	}
	d.origin, d.done = origin, make(chan struct{})
	if d.w.Editable {
		d.set(idAddress, Shown(origin)) // what is contacted is what is on the screen
	}
	d.busy(true)
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	done := d.done
	go func() {
		defer close(done)
		defer cancel()
		err := d.a.Install(ctx, origin, func(l string) {
			d.mu.Lock()
			d.line = l
			d.mu.Unlock()
			d.post(wmProgress)
		})
		d.mu.Lock()
		d.err = err
		d.mu.Unlock()
		d.post(wmFinished)
	}()
}

func (d *dialog) proc(hwnd, msg, wparam, _ uintptr) uintptr {
	d.hwnd = hwnd
	switch msg {
	case wmInitDialog:
		if d.w.Editable {
			d.set(idAddress, d.w.Address)
		} else {
			d.set(idAddress, Wrap(d.w.Address, lineWidth))
		}
		if d.w.Domain != "" {
			d.enlarge(idDomain)
		}
		if d.w.Website { // Enter is Cancel
			_, _, _ = procSend.Call(hwnd, dmSetDefID, idCancel, 0)
		}
		if windowShown != nil {
			windowShown(hwnd)
		}
		return 1
	case wmCommand:
		switch wparam & 0xffff {
		case idInstall:
			if d.w.Install != "" && !d.over {
				d.install()
			} else if d.w.Open { // the default button of a window that only offers Open
				d.open()
			}
		case idOpen:
			d.open()
		case idCancel:
			if d.cancel != nil {
				d.cancel()
			}
			d.end()
		}
		return 1
	case wmClose:
		if d.cancel != nil {
			d.cancel()
		}
		d.end()
		return 1
	case wmProgress:
		d.mu.Lock()
		l := d.line
		d.mu.Unlock()
		d.set(idProgress, l)
		return 1
	case wmFinished:
		d.mu.Lock()
		err := d.err
		d.mu.Unlock()
		if err == nil {
			d.end()
			return 1
		}
		d.set(idProgress, PlainError(err, d.origin))
		d.busy(false)
		var older *OlderError
		var said Notice
		switch {
		case errors.As(err, &older):
			d.set(idProgress, older.Error()+" Press the button again to install it.")
		case errors.As(err, &said): // done, with something to read
			d.over = true
			d.enable(idInstall, false)
			d.set(idCancel, "Close")
		}
		return 1
	}
	return 0
}

func (d *dialog) open() {
	if err := d.a.Open(); err != nil {
		d.set(idProgress, "foxsync could not be opened; open it from the Start menu.")
		return
	}
	d.end()
}

// enlarge writes a control in bold letters half as large again.
func (d *dialog) enlarge(id int) {
	var lf struct {
		Height, Width, Escapement, Orientation, Weight int32
		Rest                                           [8]byte
		Face                                           [32]uint16
	}
	f, _, _ := procSend.Call(d.hwnd, wmGetFont, 0, 0)
	if f == 0 {
		return
	}
	if n, _, _ := procGetObject.Call(f, unsafe.Sizeof(lf), uintptr(unsafe.Pointer(&lf))); n == 0 {
		return
	}
	lf.Height, lf.Width, lf.Weight = lf.Height*3/2, 0, 700
	if d.font, _, _ = procCreateFont.Call(uintptr(unsafe.Pointer(&lf))); d.font != 0 {
		_, _, _ = procSendDlgItem.Call(d.hwnd, uintptr(id), wmSetFont, d.font, 1)
	}
}

// lineWidth is how many characters of an address go on a line.
const lineWidth = 46

// template is the DLGTEMPLATE of the window, in dialog units, so that it grows with the font and the screen.
func template(w Window) []byte {
	const (
		popup, caption, sysMenu, minimize, visible, child = 0x80000000, 0x00C00000, 0x00080000, 0x00020000, 0x10000000, 0x40000000
		modalFrame, center, shellFont                     = 0x80, 0x0800, 0x48
		border, tabStop, autoScroll, defButton, noPrefix  = 0x00800000, 0x00010000, 0x80, 0x1, 0x80
		button, edit, static                              = 0x0080, 0x0081, 0x0082
		editStatic                                        = 0x2000
		width                                             = 260
	)
	type item struct {
		class        uint16
		style        uint32
		x, y, cx, cy int16
		id           uint16
		text         string
	}
	text := uint32(noPrefix)
	address := item{edit, border | tabStop | autoScroll, 10, 34, width - 20, 13, idAddress, ""}
	lines := int16(1)
	if !w.Editable { // shown whole, on as many lines as it takes
		lines = int16(strings.Count(Wrap(w.Address, lineWidth), "\n") + 1)
		address = item{static, text | editStatic, 10, 34, width - 20, 9 * lines, idAddress, ""}
	}
	y := int16(34) + max(13, 9*lines) + 4
	items := []item{
		{static, text, 10, 8, width - 20, 10, idHeading, w.Heading},
		{static, text, 10, 24, width - 20, 9, idLabel, "Address of your foxsync server"},
		address,
	}
	if w.Domain != "" {
		items = append(items, item{static, text, 10, y, width - 20, 28, idDomain, "It belongs to:\r\n" + w.Domain})
		y += 32
	}
	items = append(items, item{static, text, 10, y, width - 20, 45, idNote, w.Note},
		item{static, text, 10, y + 48, width - 20, 36, idProgress, ""})
	y += 90
	x := int16(width - 60)
	cancel := "Cancel"
	if w.Install == "" {
		cancel = "Close"
	}
	cancelStyle := uint32(tabStop)
	if w.Website {
		cancelStyle |= defButton
	}
	items = append(items, item{button, cancelStyle, x, y, 50, 14, idCancel, cancel})
	if w.Install != "" {
		x -= 56
		style := uint32(tabStop)
		if !w.Open && !w.Website {
			style |= defButton
		}
		items = append(items, item{button, style, x, y, 50, 14, idInstall, w.Install})
	}
	if w.Open {
		x -= 56
		items = append(items, item{button, tabStop | defButton, x, y, 50, 14, idOpen, "Open"})
	}

	var b []byte
	le := binary.LittleEndian
	u16 := func(v ...uint16) {
		for _, x := range v {
			b = le.AppendUint16(b, x)
		}
	}
	u32 := func(v uint32) { b = le.AppendUint32(b, v) }
	str := func(s string) { u16(append(utf16.Encode([]rune(s)), 0)...) }
	u32(popup | caption | sysMenu | minimize | visible | modalFrame | center | shellFont)
	u32(0)
	u16(uint16(len(items)), 0, 0, width, uint16(y+22))
	u16(0, 0) // no menu, the dialog class
	str(WindowTitle)
	u16(9)
	str("MS Shell Dlg")
	for _, it := range items {
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
		u32(it.style | child | visible)
		u32(0)
		u16(uint16(it.x), uint16(it.y), uint16(it.cx), uint16(it.cy), it.id)
		u16(0xffff, it.class)
		str(it.text)
		u16(0)
	}
	return b
}
