//go:build windows || (linux && cgo)

package ui

import (
	"sync"

	"gioui.org/app"
	"gioui.org/io/event"
	"gioui.org/io/system"
	"gioui.org/op"
	"gioui.org/unit"
)

// Available reports whether this build has the settings window.
const Available = true

// PageKeep asks Show to keep the page the window is on.
const PageKeep Page = -1

// Window is the settings window. It exists only while it is open: closing it frees the GPU surface and every
// widget, and Sidekick goes on in the tray. A closed window costs nothing; an open one redraws only when something
// changes.
type Window struct {
	title string
	state func() State
	act   Actions
	// OnError is told why the window closed when it could not go on, e.g. without a working graphics driver. Set it
	// before the first Show.
	OnError func(error)
	// OnOpen is told when the window opens and when it is closed. It is called under the window's lock: it must be
	// quick and must not call the window. Set it before the first Show.
	OnOpen func(open bool)

	mu    sync.Mutex
	win   *app.Window
	drawn bool  // the open window has drawn a frame
	last  Page  // the page the window was on when it last closed
	goTo  *Page // a page Show asked for while the window is open
	again bool  // Show was called and no frame was drawn since: a window that is closing opens again
}

// NewWindow returns the settings window, closed. state is called for every frame and must be quick.
func NewWindow(title string, state func() State, act Actions) *Window {
	return &Window{title: title, state: state, act: act}
}

// Show opens the window on page, or brings it to the front when it is open. PageKeep keeps the current page.
func (w *Window) Show(page Page) {
	w.mu.Lock()
	if w.win == nil {
		w.open(page)
		w.mu.Unlock()
		return
	}
	if page != PageKeep {
		w.goTo = &page
	}
	w.again = true
	win, drawn := w.win, w.drawn
	// Not under the lock: Perform waits for the window's thread, whose frames take it.
	w.mu.Unlock()
	if drawn { // a window that is still opening comes to the front by itself
		perform(win, system.ActionRaise)
	}
	win.Invalidate()
}

// open starts the window. The caller holds mu.
func (w *Window) open(page Page) {
	if page == PageKeep {
		page = w.last
	}
	w.win, w.drawn, w.again, w.goTo = new(app.Window), false, false, nil
	if w.OnOpen != nil {
		w.OnOpen(true)
	}
	go w.loop(w.win, page)
}

// perform is win.Perform for a window that may be closing right now: Gio panics when it is gone already.
func perform(win *app.Window, a system.Action) {
	defer func() { _ = recover() }()
	win.Perform(a)
}

// Refresh redraws the window with a fresh State when it is open.
func (w *Window) Refresh() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.win != nil {
		w.win.Invalidate()
	}
}

// IsOpen reports whether the window is open.
func (w *Window) IsOpen() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.win != nil
}

// Close closes the window when it is open.
func (w *Window) Close() {
	w.mu.Lock()
	win := w.win
	w.mu.Unlock()
	if win != nil {
		perform(win, system.ActionClose)
	}
}

func (w *Window) loop(win *app.Window, page Page) {
	win.Option(
		app.Title(w.title),
		app.Size(unit.Dp(1040), unit.Dp(740)),
		app.MinSize(unit.Dp(820), unit.Dp(560)),
	)
	u := newUI(w.act, page)
	var ops op.Ops
	for {
		switch e := win.Event().(type) {
		case app.DestroyEvent:
			w.closed(win, u.page, e.Err)
			if e.Err != nil && w.OnError != nil {
				w.OnError(e.Err)
			}
			return
		case app.FrameEvent:
			w.mu.Lock()
			w.drawn, w.again = true, false
			if w.goTo != nil {
				u.page, w.goTo = *w.goTo, nil
			}
			w.mu.Unlock()
			gtx := app.NewContext(&ops, e)
			u.Layout(gtx, w.state())
			e.Frame(gtx.Ops)
		default:
			platformEvent(e)
		}
	}
}

// closed notes that win, last on page, is gone, and opens a new window when Show was called while it was closing.
func (w *Window) closed(win *app.Window, page Page, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last = page
	if w.win != win {
		return
	}
	w.win = nil
	if w.again && err == nil {
		page := PageKeep
		if w.goTo != nil {
			page = *w.goTo
		}
		w.open(page)
	} else if w.OnOpen != nil {
		w.OnOpen(false)
	}
}

var _ event.Event = app.FrameEvent{}
