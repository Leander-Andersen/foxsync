package service

import (
	"errors"

	"golang.org/x/sys/windows/registry"
)

const (
	runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
	// where Task Manager and Settings note that an entry is switched off: only read, never written. An odd first byte
	// means off.
	approvedKey = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
)

func sysReadStartup(name string) (cmd string, off bool, err error) {
	if !realSystem() {
		return "", false, nil
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer k.Close()
	cmd, _, err = k.GetStringValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	if a, aerr := registry.OpenKey(registry.CURRENT_USER, approvedKey, registry.QUERY_VALUE); aerr == nil {
		defer a.Close()
		if b, _, berr := a.GetBinaryValue(name); berr == nil && len(b) > 0 {
			off = b[0]&1 == 1
		}
	}
	return cmd, off, err
}

func sysWriteStartup(name, cmd string) error {
	if !realSystem() {
		return nil
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(name, cmd)
}

func sysDeleteStartup(name string) error {
	if !realSystem() {
		return nil
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
