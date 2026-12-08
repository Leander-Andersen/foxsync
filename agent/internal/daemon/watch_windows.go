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
	mu     sync.Mutex
	dirs   map[string]*dirWatch
	closed bool
	wake   chan<- struct{}
}

// dirWatch is one watched directory: its handle belongs to its loop, which is the only one that closes it (a handle
// must not be closed while a ReadDirectoryChangesW on it is pending in another goroutine).
type dirWatch struct {
	h    windows.Handle
	done chan struct{}
}

func newWatcher(wake chan<- struct{}) *dirWatcher {
	return &dirWatcher{dirs: map[string]*dirWatch{}, wake: wake}
}

func (w *dirWatcher) ok() bool { return true }

// Close stops every loop: the pending read is cancelled, then each loop closes its own handle and ends.
func (w *dirWatcher) Close() {
	w.mu.Lock()
	w.closed = true
	var all []*dirWatch
	for _, d := range w.dirs {
		all = append(all, d)
	}
	w.mu.Unlock()
	for _, d := range all {
		_ = windows.CancelIoEx(d.h, nil)
	}
	for _, d := range all {
		<-d.done
	}
}

// Watch adds the profile directories not watched yet (also those whose loop ended, for example because the folder was
// deleted and made again).
func (w *dirWatcher) Watch(dirs []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	for _, d := range dirs {
		if _, ok := w.dirs[d]; ok {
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
		dw := &dirWatch{h: h, done: make(chan struct{})}
		w.dirs[d] = dw
		go w.loop(d, dw)
	}
}

func (w *dirWatcher) loop(dir string, dw *dirWatch) {
	defer close(dw.done)
	defer func() {
		// forget the directory first, so the next Watch can set it up again, then release the handle
		w.mu.Lock()
		if w.dirs[dir] == dw {
			delete(w.dirs, dir)
		}
		w.mu.Unlock()
		_ = windows.CloseHandle(dw.h)
	}()
	buf := make([]byte, 16*1024)
	const mask = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_LAST_WRITE | windows.FILE_NOTIFY_CHANGE_ATTRIBUTES
	for {
		var n uint32
		if err := windows.ReadDirectoryChanges(dw.h, &buf[0], uint32(len(buf)), false, mask, &n, nil, 0); err != nil {
			return // cancelled by Close, or the directory is gone: Watch sets it up again if it comes back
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
