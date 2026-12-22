//go:build !windows

package autostart

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

// entryPaths are the entry's file and the one it had until 0.39.0.
func entryPaths() (path, old string, err error) {
	if runtime.GOOS == "darwin" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", "", err
		}
		dir := filepath.Join(home, "Library", "LaunchAgents")
		return filepath.Join(dir, unixName+".plist"), filepath.Join(dir, oldName+".plist"), nil
	}
	cfg, err := os.UserConfigDir() // honours XDG_CONFIG_HOME
	if err != nil {
		return "", "", err
	}
	dir := filepath.Join(cfg, "autostart")
	return filepath.Join(dir, unixName+".desktop"), filepath.Join(dir, oldUnixName+".desktop"), nil
}

// Enabled reports whether the uploader starts at login.
func Enabled() bool {
	path, old, err := entryPaths()
	if err != nil {
		return false
	}
	for _, p := range []string{path, old} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// Set turns start-at-login on or off for the executable exe.
func Set(enabled bool, exe string) error {
	p, old, err := entryPaths()
	if err != nil {
		return err
	}
	if !enabled {
		return errors.Join(remove(old), remove(p))
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	content := desktopEntry(exe)
	if runtime.GOOS == "darwin" {
		content = plist(exe)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		return err
	}
	return remove(old)
}

func remove(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
