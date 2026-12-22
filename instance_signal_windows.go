//go:build windows

package main

import (
	"context"

	"golang.org/x/sys/windows"
)

// The events another Sidekick process signals to the running one. Like the instance mutex they belong to the
// interactive session.
const (
	instanceShow = `Local\CRSidekickShow` // open the window
	instanceQuit = `Local\CRSidekickQuit` // quit, for the setup to replace the executable
)

// oldInstanceEvents are the names a running 0.38 listens to.
var oldInstanceEvents = map[string]string{
	instanceShow: `Local\ChronicleSidekickShow`,
	instanceQuit: `Local\ChronicleSidekickQuit`,
}

var allowSetForegroundWindow = windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow")

// signalInstance signals the running Sidekick; false when it does not listen (a version before 0.38).
func signalInstance(event string) bool {
	return signalEvent(event) || signalEvent(oldInstanceEvents[event])
}

func signalEvent(event string) bool {
	name, err := windows.UTF16PtrFromString(event)
	if err != nil {
		return false
	}
	h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	// The user started this process, so it may bring a window to the front; pass that on to the running one.
	const anyProcess = ^uintptr(0)
	_, _, _ = allowSetForegroundWindow.Call(anyProcess)
	return windows.SetEvent(h) == nil
}

// listenInstance calls show and quit when another process signals them, until ctx ends.
func listenInstance(ctx context.Context, show, quit func()) {
	handles := make([]windows.Handle, 0, 3)
	defer func() {
		for _, h := range handles {
			_ = windows.CloseHandle(h)
		}
	}()
	for _, event := range []string{instanceShow, instanceQuit, ""} {
		var name *uint16
		if event != "" {
			var err error
			if name, err = windows.UTF16PtrFromString(event); err != nil {
				return
			}
		}
		// ERROR_ALREADY_EXISTS comes with a good handle.
		h, err := windows.CreateEvent(nil, 0, 0, name)
		if h == 0 {
			_ = err
			return
		}
		handles = append(handles, h)
	}
	// The third event has no name: the end of ctx wakes the wait.
	stop, stopped := handles[2], make(chan struct{})
	defer func() { <-stopped }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		defer close(stopped)
		<-ctx.Done()
		_ = windows.SetEvent(stop)
	}()
	for {
		which, err := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
		if err != nil {
			return
		}
		switch which {
		case windows.WAIT_OBJECT_0:
			show()
		case windows.WAIT_OBJECT_0 + 1:
			quit()
			return
		default:
			return
		}
	}
}
