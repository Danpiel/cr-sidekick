package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// A frozen Sidekick leaves no trace: nothing crashes, the tray and the window just stop answering. The freeze watch
// takes the locks everything else needs, and when they stay taken it writes what every goroutine is waiting for to
// freeze.log, next to uploader.log.
const (
	freezeLogName = "freeze.log"
	freezeEvery   = 15 * time.Second
	freezeAfter   = 30 * time.Second
)

// watchFreeze probes every freezeEvery until ctx ends.
func (a *app) watchFreeze(ctx context.Context) {
	tick := time.NewTicker(freezeEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		a.probeFreeze(ctx, freezeAfter)
	}
}

// probeFreeze reports a freeze that lasts longer than limit, then waits for its end. It returns whether there was one.
func (a *app) probeFreeze(ctx context.Context, limit time.Duration) bool {
	free := make(chan struct{})
	go func() {
		_ = a.store.Get()
		a.mu.Lock()
		//lint:ignore SA2001 only whether the lock is free matters
		a.mu.Unlock()
		close(free)
	}()
	// Two halves: a computer that slept through the first one gets the second to answer.
	for range 2 {
		t := time.NewTimer(limit / 2)
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-free:
			t.Stop()
			return false
		case <-t.C:
		}
	}
	path := filepath.Join(a.dataDir, freezeLogName)
	err := os.WriteFile(path, allStacks(), 0o600)
	a.logger.Error("Sidekick is frozen", "for", limit, "trace", path, "err", err)
	select {
	case <-ctx.Done():
	case <-free:
		a.logger.Info("Sidekick is answering again")
	}
	return true
}

// allStacks is the stack of every goroutine.
func allStacks() []byte {
	buf := make([]byte, 1<<20)
	return buf[:runtime.Stack(buf, true)]
}
