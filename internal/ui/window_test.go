//go:build windows || (linux && cgo)

package ui

import (
	"errors"
	"slices"
	"testing"

	"gioui.org/app"
)

// Sidekick keeps a normal priority until OnOpen(false): every way a window goes has to end with it.
func TestClosedWindowIsReported(t *testing.T) {
	for _, tc := range []struct {
		name  string
		again bool // Show was called and the window has not drawn since
		err   error
	}{
		{name: "closed by the user"},
		{name: "no working graphics driver", again: true, err: errors.New("no driver")},
	} {
		var opens []bool
		w := NewWindow("test", func() State { return State{} }, NoActions{})
		w.OnOpen = func(open bool) { opens = append(opens, open) }
		win := new(app.Window)
		w.win, w.again = win, tc.again

		w.closed(new(app.Window), 1, nil) // one that was replaced before it was gone
		if !w.IsOpen() || len(opens) != 0 {
			t.Errorf("%s: an older window's end closed the open one: %v", tc.name, opens)
		}
		w.closed(win, 2, tc.err)
		if w.IsOpen() || w.last != 2 || !slices.Equal(opens, []bool{false}) {
			t.Errorf("%s: open %v, page %d, reported %v", tc.name, w.IsOpen(), w.last, opens)
		}
	}
}
