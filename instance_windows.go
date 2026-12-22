//go:build windows

package main

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

// The tray and login item are scoped to the interactive Windows session, so
// the singleton follows the same boundary.
const (
	instanceMutexName = `Local\CRSidekick`
	// oldInstanceMutexName is what a Sidekick before 0.39.0 holds: the two never run together.
	oldInstanceMutexName = `Local\ChronicleSidekick`
)

type windowsInstanceLock []windows.Handle

func acquireInstance(string) (instanceLock, error) {
	var lock windowsInstanceLock
	for _, name := range []string{instanceMutexName, oldInstanceMutexName} {
		handle, err := acquireMutex(name)
		if err != nil {
			_ = lock.Close()
			return nil, err
		}
		lock = append(lock, handle)
	}
	return lock, nil
}

func acquireMutex(mutex string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(mutex)
	if err != nil {
		return 0, fmt.Errorf("encode instance mutex name: %w", err)
	}
	handle, err := windows.CreateMutex(nil, false, name)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if handle != 0 {
			_ = windows.CloseHandle(handle)
		}
		return 0, errAlreadyRunning
	}
	if err != nil {
		return 0, fmt.Errorf("create instance mutex: %w", err)
	}
	return handle, nil
}

func (l windowsInstanceLock) Close() error {
	var errs []error
	for _, handle := range l {
		errs = append(errs, windows.CloseHandle(handle))
	}
	return errors.Join(errs...)
}
