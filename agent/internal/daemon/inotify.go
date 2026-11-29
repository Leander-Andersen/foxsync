package daemon

import (
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// inotify wakes the daemon when a profile's lock files change, so browser start/exit is noticed
// at once; the periodic tick stays as the fallback and the safety net.
type inotify struct {
	f    *os.File
	fd   int
	mu   sync.Mutex
	seen map[string]bool
	wake chan<- struct{}
}

func newInotify(wake chan<- struct{}) *inotify {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return &inotify{fd: -1}
	}
	i := &inotify{fd: fd, f: os.NewFile(uintptr(fd), "inotify"), seen: map[string]bool{}, wake: wake}
	go i.loop()
	return i
}

func (i *inotify) ok() bool { return i.f != nil }

func (i *inotify) Close() {
	if i.f != nil {
		_ = i.f.Close()
	}
}

// Watch adds the profile directories not watched yet.
func (i *inotify) Watch(dirs []string) {
	if i.f == nil {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, d := range dirs {
		if i.seen[d] {
			continue
		}
		if _, err := unix.InotifyAddWatch(i.fd, d, unix.IN_CREATE|unix.IN_DELETE|unix.IN_MOVED_TO|unix.IN_MOVED_FROM|unix.IN_ATTRIB|unix.IN_CLOSE_WRITE); err == nil {
			i.seen[d] = true
		}
	}
}

func (i *inotify) loop() {
	buf := make([]byte, 16*(unix.SizeofInotifyEvent+unix.NAME_MAX+1))
	for {
		n, err := i.f.Read(buf)
		if err != nil {
			return
		}
		for off := 0; off < n; {
			ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[off]))
			nameLen := int(ev.Len)
			name := ""
			if nameLen > 0 {
				b := buf[off+unix.SizeofInotifyEvent : off+unix.SizeofInotifyEvent+nameLen]
				for j, c := range b {
					if c == 0 {
						b = b[:j]
						break
					}
				}
				name = filepath.Base(string(b))
			}
			off += unix.SizeofInotifyEvent + nameLen
			if name == "lock" || name == ".parentlock" || name == "parent.lock" || name == "compatibility.ini" {
				select {
				case i.wake <- struct{}{}:
				default:
				}
			}
		}
	}
}
