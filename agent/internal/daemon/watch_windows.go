//go:build windows

package daemon

import (
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/windows"
)

const watcherName = "ReadDirectoryChangesW"

// dirWatcher wakes the daemon when a profile's lock files change (one blocking ReadDirectoryChangesW loop per
// directory), so browser start/exit is noticed at once; the periodic tick stays as the fallback.
type dirWatcher struct {
	mu      sync.Mutex
	seen    map[string]bool
	handles []windows.Handle
	closed  bool
	wake    chan<- struct{}
}

func newWatcher(wake chan<- struct{}) *dirWatcher {
	return &dirWatcher{seen: map[string]bool{}, wake: wake}
}

func (w *dirWatcher) ok() bool { return true }

func (w *dirWatcher) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	for _, h := range w.handles {
		_ = windows.CancelIoEx(h, nil)
		_ = windows.CloseHandle(h)
	}
	w.handles = nil
}

// Watch adds the profile directories not watched yet.
func (w *dirWatcher) Watch(dirs []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	for _, d := range dirs {
		if w.seen[d] {
			continue
		}
		p, err := windows.UTF16PtrFromString(filepath.Clean(d))
		if err != nil {
			continue
		}
		h, err := windows.CreateFile(p, windows.FILE_LIST_DIRECTORY,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
			windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			continue
		}
		w.seen[d] = true
		w.handles = append(w.handles, h)
		go w.loop(h)
	}
}

func (w *dirWatcher) loop(h windows.Handle) {
	buf := make([]byte, 16*1024)
	const mask = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_LAST_WRITE | windows.FILE_NOTIFY_CHANGE_ATTRIBUTES
	for {
		var n uint32
		if err := windows.ReadDirectoryChanges(h, &buf[0], uint32(len(buf)), false, mask, &n, nil, 0); err != nil {
			return // the handle was closed
		}
		if n == 0 { // buffer overflowed: something changed, we do not know what
			w.poke()
			continue
		}
		for _, name := range parseNotifyBuffer(buf[:n]) {
			if isWatchedName(strings.TrimSpace(name)) {
				w.poke()
				break
			}
		}
	}
}

func (w *dirWatcher) poke() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}
