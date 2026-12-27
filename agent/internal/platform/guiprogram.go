package platform

import "debug/pe"

// GUIProgram reports whether the file at path is a Windows program without a console (linked -H windowsgui).
func GUIProgram(path string) bool {
	f, err := pe.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	const gui = 2 // IMAGE_SUBSYSTEM_WINDOWS_GUI
	h, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	return ok && h.Subsystem == gui
}
