package platform

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// A Windows program is either a console program (a terminal window opens when it is started from Task Scheduler, the
// Run key or a shortcut) or a GUI program (no window, but no output in a terminal either). foxsync needs both: the CLI
// must print, the background programs must not show a window. Instead of shipping a second signed file, the GUI
// program is made on the computer from the verified console program by changing one field of its PE header, the
// subsystem (3, console, to 2, GUI): foxsyncw.exe next to foxsync.exe, rewritten whenever foxsync.exe changes.
// Only the logon task, the tray's Run key and the Start Menu shortcut use foxsyncw.exe.

// GUIName is the file name of the window-less copy.
const GUIName = "foxsyncw.exe"

const (
	subsystemGUI     = 2
	subsystemConsole = 3
)

// PatchSubsystemGUI returns a copy of the PE image with the subsystem set to GUI. It refuses anything that is not a
// PE32 or PE32+ image that is currently a console or GUI program.
func PatchSubsystemGUI(img []byte) ([]byte, error) {
	if len(img) < 0x40 || img[0] != 'M' || img[1] != 'Z' {
		return nil, errors.New("not a PE file")
	}
	pe := int(binary.LittleEndian.Uint32(img[0x3C:]))
	// "PE\0\0" (4) + COFF header (20) + optional header; Subsystem is at offset 68 of the optional header in both PE32 and PE32+
	if pe < 0 || pe+24+70 > len(img) || string(img[pe:pe+4]) != "PE\x00\x00" {
		return nil, errors.New("not a PE file")
	}
	opt := pe + 24
	if m := binary.LittleEndian.Uint16(img[opt:]); m != 0x10b && m != 0x20b {
		return nil, fmt.Errorf("unknown PE optional header %#x", m)
	}
	cur := binary.LittleEndian.Uint16(img[opt+68:])
	if cur != subsystemConsole && cur != subsystemGUI {
		return nil, fmt.Errorf("unexpected PE subsystem %d", cur)
	}
	out := append([]byte(nil), img...)
	binary.LittleEndian.PutUint16(out[opt+68:], subsystemGUI)
	return out, nil
}

// ConsoleExeFor maps the path of the GUI copy back to the console program it is made from (any other path is returned
// unchanged). The updater replaces the console program only.
func ConsoleExeFor(exe string) string {
	if strings.EqualFold(filepath.Base(exe), GUIName) {
		return filepath.Join(filepath.Dir(exe), "foxsync.exe")
	}
	return exe
}

// GUICopyPath is where the window-less copy of the console program exe lives.
func GUICopyPath(exe string) string {
	return filepath.Join(filepath.Dir(ConsoleExeFor(exe)), GUIName)
}

// EnsureGUICopy makes (or refreshes) foxsyncw.exe from the console program next to it and returns its path. The copy
// is current when it has the same size and is not older than the console program. A running copy cannot be
// overwritten on Windows but can be renamed, so the old file is moved aside first (and removed on a later call).
func EnsureGUICopy(exe string) (string, error) {
	src := ConsoleExeFor(exe)
	dst := GUICopyPath(exe)
	si, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if di, err := os.Stat(dst); err == nil && di.Size() == si.Size() && !di.ModTime().Before(si.ModTime()) {
		return dst, nil
	}
	img, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	out, err := PatchSubsystemGUI(img)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".foxsyncw-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	old, _ := filepath.Glob(dst + ".old-*")
	for _, o := range old {
		_ = os.Remove(o) // fails while that copy still runs; tried again next time
	}
	if _, err := os.Lstat(dst); err == nil {
		if err := os.Rename(dst, fmt.Sprintf("%s.old-%d", dst, time.Now().UnixNano())); err != nil {
			return "", err
		}
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// BackgroundExe is the program the logon task, the tray's Run key and the shortcut start: the window-less copy on
// Windows, exe itself everywhere else (and on Windows when the copy cannot be made).
func BackgroundExe(exe string) string {
	if runtime.GOOS != "windows" {
		return exe
	}
	if g, err := EnsureGUICopy(exe); err == nil {
		return g
	}
	return exe
}

// RelaunchPath is the program to start again after an update: when this process runs from the window-less copy, that
// copy is first rebuilt from the (new) console program, so the restart runs the new version; any other path is unchanged.
func RelaunchPath(exe string) string {
	if !strings.EqualFold(filepath.Base(exe), GUIName) {
		return exe
	}
	if g, err := EnsureGUICopy(exe); err == nil {
		return g
	}
	return exe
}
