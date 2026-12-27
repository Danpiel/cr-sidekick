//go:build !windows && !(linux && cgo)

package ui

// Available reports whether this build has the settings window: this one has not (Gio needs cgo here).
const Available = false

// PageKeep asks Show to keep the page the window is on.
const PageKeep Page = -1

// Window stands in for the settings window in builds without one; it does nothing.
type Window struct {
	// OnError is never called in this build.
	OnError func(error)
	// OnOpen is never called in this build.
	OnOpen func(open bool)
}

// NewWindow returns a window that never opens.
func NewWindow(string, func() State, Actions) *Window { return &Window{} }

// Show does nothing in this build.
func (*Window) Show(Page) {}

// Refresh does nothing in this build.
func (*Window) Refresh() {}

// Close does nothing in this build.
func (*Window) Close() {}

// IsOpen is always false in this build.
func (*Window) IsOpen() bool { return false }
