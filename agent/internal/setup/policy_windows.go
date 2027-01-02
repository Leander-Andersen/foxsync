//go:build windows

package setup

import "golang.org/x/sys/windows/registry"

func regString(root registry.Key, path string) string {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, typ, err := k.GetStringValue("ServerUrl")
	if err != nil || typ != registry.SZ {
		return ""
	}
	return v
}

// PolicyServer is the address set by policy: the computer's first, then the user's.
func PolicyServer() string {
	const path = `Software\Policies\foxsync`
	if v := regString(registry.LOCAL_MACHINE, path); v != "" {
		return v
	}
	return regString(registry.CURRENT_USER, path)
}

// InstallerServer is what the MSI was given.
func InstallerServer() string {
	if s := regString(registry.LOCAL_MACHINE, `Software\foxsync`); s != "" {
		return s
	}
	return regString(registry.CURRENT_USER, `Software\foxsync`) // the MSI for one person
}
