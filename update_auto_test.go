package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Danpiel/cr-sidekick/internal/engine"
)

func TestDecideAutoUpdate(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		current, latest   string
		off, native, busy bool
		want              autoUpdate
	}{
		"newer":                {current: "0.27.0", latest: "0.28.0", want: autoUpdateInstall},
		"newer patch":          {current: "0.27.0", latest: "0.27.1", want: autoUpdateInstall},
		"busy":                 {current: "0.27.0", latest: "0.28.0", busy: true, want: autoUpdateWait},
		"switched off":         {current: "0.27.0", latest: "0.28.0", off: true, want: autoUpdateSkip},
		"off while busy":       {current: "0.27.0", latest: "0.28.0", off: true, busy: true, want: autoUpdateSkip},
		"macOS: Sparkle":       {current: "0.27.0", latest: "0.28.0", native: true, want: autoUpdateSkip},
		"development build":    {current: "dev", latest: "0.28.0", want: autoUpdateSkip},
		"no version":           {current: "", latest: "0.28.0", want: autoUpdateSkip},
		"current":              {current: "0.28.0", latest: "0.28.0", want: autoUpdateSkip},
		"older":                {current: "0.28.0", latest: "0.27.0", want: autoUpdateSkip},
		"nothing found":        {current: "0.27.0", latest: "", want: autoUpdateSkip},
		"busy with no release": {current: "0.27.0", latest: "", busy: true, want: autoUpdateSkip},
	} {
		require.Equal(t, tc.want, decideAutoUpdate(tc.current, tc.latest, tc.off, tc.native, tc.busy), name)
	}
}

func TestEngineBusy(t *testing.T) {
	t.Parallel()
	require.True(t, engineBusy(engine.StateUploading))
	require.True(t, engineBusy(engine.StateFinalizing))
	for _, s := range []engine.State{engine.StateIdle, engine.StateNoLog, engine.StateWaiting, engine.StateRecording, engine.StateUploaded, engine.StateReconnect} {
		require.False(t, engineBusy(s), s)
	}
}

// The update marker carries what was installed across the restart, once, and only to the version it names.
func TestUpdateNote(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, ok := takeUpdateNote(dir, "0.28.0")
	require.False(t, ok, "no marker")

	require.NoError(t, writeUpdateNote(dir, updateNote{From: "0.27.0", To: "0.28.0"}))
	note, ok := takeUpdateNote(dir, "0.28.0")
	require.True(t, ok)
	require.Equal(t, updateNote{From: "0.27.0", To: "0.28.0"}, note)
	_, ok = takeUpdateNote(dir, "0.28.0")
	require.False(t, ok, "told once")
	require.NoFileExists(t, filepath.Join(dir, updateMarker))

	require.NoError(t, writeUpdateNote(dir, updateNote{From: "0.27.0", To: "0.28.0"}))
	_, ok = takeUpdateNote(dir, "0.27.0")
	require.False(t, ok, "the old version still runs: nothing to tell")
	require.NoFileExists(t, filepath.Join(dir, updateMarker), "and the marker is gone")

	require.NoError(t, os.WriteFile(filepath.Join(dir, updateMarker), []byte("not json"), 0o600))
	_, ok = takeUpdateNote(dir, "0.28.0")
	require.False(t, ok)

	require.NoError(t, writeUpdateNote(dir, updateNote{From: "0.27.0"}))
	require.NoFileExists(t, filepath.Join(dir, updateMarker), "no version, no marker")
	require.NoError(t, writeUpdateNote("", updateNote{To: "1"}))
}
