//go:build windows

package autostart

import (
	"errors"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
	// approvedKey is where Windows keeps the user's own switch for the entry (Task Manager, Settings), by its name.
	approvedKey = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
)

// Enabled reports whether the uploader starts at login.
func Enabled() bool { return entries{runKey, approvedKey}.enabled() }

// Set turns start-at-login on or off for the executable exe. It also takes the place of the entry's name from before
// 0.39.0.
func Set(enabled bool, exe string) error { return entries{runKey, approvedKey}.set(enabled, exe) }

type entries struct{ run, approved string }

func (e entries) enabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, e.run, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	for _, name := range []string{Name, oldName} {
		if _, _, err := k.GetStringValue(name); err == nil {
			return true
		}
	}
	return false
}

func (e entries) set(enabled bool, exe string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, e.run, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !enabled {
		return errors.Join(deleteValue(k, oldName), deleteValue(k, Name))
	}
	// A Sidekick switched off in Task Manager stays off: the switch goes first, so the new entry is never on.
	if _, _, err := k.GetStringValue(oldName); err == nil {
		if err := e.moveApproval(); err != nil {
			return err
		}
	}
	if err := k.SetStringValue(Name, `"`+strings.ReplaceAll(exe, `"`, "")+`" `+backgroundArg); err != nil {
		return err
	}
	return deleteValue(k, oldName)
}

func (e entries) moveApproval() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, e.approved, registry.SET_VALUE|registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer k.Close()
	value, _, err := k.GetBinaryValue(oldName)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := k.SetBinaryValue(Name, value); err != nil {
		return err
	}
	return deleteValue(k, oldName)
}

func deleteValue(k registry.Key, name string) error {
	if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
