package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Danpiel/cr-sidekick/internal/store"
	"github.com/Danpiel/cr-sidekick/internal/wowdir"
)

// A drive that does not answer holds the look for WoW: askers get "not yet" in the time they gave, share the one look
// under way, and are told when it ends.
func TestFinderDoesNotHoldItsAskers(t *testing.T) {
	t.Parallel()
	release, told := make(chan struct{}), make(chan struct{}, 1)
	looks := 0
	f := &wowFinder{onDone: func() { told <- struct{}{} }}
	detect := func() []wowdir.Install {
		looks++ // one look at a time, so no lock
		<-release
		return []wowdir.Install{{Dir: `D:\WoW`}}
	}
	for range 3 {
		found, ok := f.installs(detect, 10*time.Millisecond)
		require.False(t, ok)
		require.Empty(t, found)
	}
	close(release)
	found, ok := f.installs(detect, -1)
	require.True(t, ok)
	require.Len(t, found, 1)
	select {
	case <-told:
	case <-time.After(5 * time.Second):
		t.Fatal("nobody was told that the look ended")
	}
	_, ok = f.installs(detect, 0)
	require.True(t, ok, "the last answer is used until the next look")
	require.Equal(t, 1, looks)
}

// Something that keeps the settings locked is written down with what every goroutine waits for.
func TestProbeFreezeWritesTheStacks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.json"))
	require.NoError(t, err)
	a := &app{store: st, dataDir: dir, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	require.False(t, a.probeFreeze(t.Context(), 5*time.Second))
	require.NoFileExists(t, filepath.Join(dir, freezeLogName))

	a.mu.Lock()
	time.AfterFunc(300*time.Millisecond, a.mu.Unlock)
	require.True(t, a.probeFreeze(t.Context(), 40*time.Millisecond))
	trace, err := os.ReadFile(filepath.Join(dir, freezeLogName))
	require.NoError(t, err)
	require.True(t, strings.Contains(string(trace), "goroutine "), "freeze.log holds the stacks")
}
