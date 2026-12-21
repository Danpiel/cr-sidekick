package main

import (
	"sync"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/wowdir"
)

// finderTTL is how long the folders found on this computer are used before the next look, which runs in the
// background.
const finderTTL = 30 * time.Second

// wowFinder looks for WoW on this computer: what a fresh install does until the folder list is managed by hand. The
// look reads the registry and folders on every drive, and one sleeping or failing drive holds it for many seconds, so
// there is one look at a time and its last answer is shared: the engine, the guild sync and the window ask every few
// seconds.
type wowFinder struct {
	detect func() []wowdir.Install // nil: the real look
	onDone func()                  // called after each look that changed what is known

	mu      sync.Mutex
	found   []wowdir.Install
	at      time.Time     // when the last look ended; zero before the first one did
	looking chan struct{} // closed when the look under way ends; nil when there is none
}

// installs is what the last look found. Before the first look has ended it waits for it, at most wait (a negative
// wait has no limit); ok is false when that was not enough.
func (f *wowFinder) installs(detect func() []wowdir.Install, wait time.Duration) (found []wowdir.Install, ok bool) {
	f.mu.Lock()
	if f.looking == nil && (f.at.IsZero() || time.Since(f.at) > finderTTL) {
		f.looking = make(chan struct{})
		if f.detect != nil {
			detect = f.detect
		}
		go f.look(detect, f.looking)
	}
	looking, known := f.looking, !f.at.IsZero()
	f.mu.Unlock()
	if !known {
		if wait < 0 {
			<-looking
		} else {
			t := time.NewTimer(wait)
			defer t.Stop()
			select {
			case <-looking:
			case <-t.C:
				return nil, false
			}
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]wowdir.Install(nil), f.found...), true
}

func (f *wowFinder) look(detect func() []wowdir.Install, done chan struct{}) {
	found := detect()
	f.mu.Lock()
	changed := f.at.IsZero() || len(found) != len(f.found)
	f.found, f.at, f.looking = found, time.Now(), nil
	f.mu.Unlock()
	close(done)
	if changed && f.onDone != nil {
		f.onDone()
	}
}
