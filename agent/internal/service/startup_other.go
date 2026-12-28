//go:build !windows

package service

// No startup entries of this kind outside Windows; tests of the Windows behaviour put a pretend registry in their place.
func sysReadStartup(string) (string, bool, error) { return "", false, nil }
func sysWriteStartup(string, string) error        { return nil }
func sysDeleteStartup(string) error               { return nil }
