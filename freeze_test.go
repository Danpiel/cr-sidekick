package main

import (
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/store"
)

// On a fresh install the folder list is still automatic. Removing a folder then looked the folders up inside
// store.Update, which holds the store's lock that the look-up needs: every later read of the settings waited forever,
// and with it the tray and the window.
func TestRemoveFolderOnAFreshInstallDoesNotFreezeTheStore(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	a := &app{store: st, logger: slog.New(slog.DiscardHandler), dirty: make(chan struct{}, 1), ctx: t.Context()}
	done := make(chan struct{})
	go func() {
		a.removeWoWFolder(filepath.Join(t.TempDir(), "_forever_"))
		_ = st.Get()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("removing a folder froze the store")
	}
	if !st.Get().WoWPathsSet {
		t.Error("the list is still automatic")
	}
}
