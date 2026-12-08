// Package paths resolves the directories foxsync uses. FOXSYNC_HOME, when set, replaces $HOME and
// also overrides the XDG variables (so tests and "second machine" simulations never touch the
// real user directories).
package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// baseDirs picks the folders the "foxsync" directories go under. Linux: XDG config and data. Windows: %APPDATA%
// (roaming) for configuration and %LOCALAPPDATA% for the data directory (keys and state must not roam). Under
// FOXSYNC_HOME (override) everything stays inside that home. getenv is a parameter so both are tested on Linux.
func baseDirs(goos, home string, override bool, getenv func(string) string) (cfg, data string) {
	if goos == "windows" {
		cfg = filepath.Join(home, "AppData", "Roaming")
		data = filepath.Join(home, "AppData", "Local")
		if !override {
			if v := getenv("APPDATA"); filepath.IsAbs(v) {
				cfg = v
			}
			if v := getenv("LOCALAPPDATA"); filepath.IsAbs(v) {
				data = v
			}
		}
		return cfg, data
	}
	cfg = filepath.Join(home, ".config")
	data = filepath.Join(home, ".local", "share")
	if !override {
		if v := getenv("XDG_CONFIG_HOME"); filepath.IsAbs(v) {
			cfg = v
		}
		if v := getenv("XDG_DATA_HOME"); filepath.IsAbs(v) {
			data = v
		}
	}
	return cfg, data
}

type Env struct {
	Home      string // treated as $HOME for browser profile discovery
	ConfigDir string // <XDG_CONFIG_HOME>/foxsync
	DataDir   string // <XDG_DATA_HOME>/foxsync (0700, secrets live here)
	XDGConfig string // XDG_CONFIG_HOME itself (autostart, systemd unit)
}

func Resolve() (Env, error) {
	home := os.Getenv("FOXSYNC_HOME")
	override := home != ""
	if !override {
		h, err := os.UserHomeDir()
		if err != nil {
			return Env{}, fmt.Errorf("cannot determine home directory: %w", err)
		}
		home = h
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return Env{}, err
	}
	home = abs
	cfg, data := baseDirs(runtime.GOOS, home, override, os.Getenv)
	return Env{
		Home:      home,
		XDGConfig: cfg,
		ConfigDir: filepath.Join(cfg, "foxsync"),
		DataDir:   filepath.Join(data, "foxsync"),
	}, nil
}

func (e Env) Join(parts ...string) string {
	return filepath.Join(append([]string{e.Home}, parts...)...)
}
