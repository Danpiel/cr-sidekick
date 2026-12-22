package main

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Danpiel/cr-sidekick/internal/engine"
)

func TestOldNamedInstall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	exe := filepath.Join(dir, "chronicle-sidekick.exe")
	require.True(t, oldNamedInstall(exe, dir))
	require.False(t, oldNamedInstall(exe, ""), "no setup was run")
	require.False(t, oldNamedInstall(exe, t.TempDir()), "a portable copy next to an installed one")
	require.False(t, oldNamedInstall(filepath.Join(dir, "cr-sidekick.exe"), dir), "renamed already")
	if runtime.GOOS == "windows" {
		require.True(t, oldNamedInstall(filepath.Join(dir, "Chronicle-Sidekick.exe"), dir+`\`))
	}
}

func TestReserveRestartWaitsForQuiet(t *testing.T) {
	t.Parallel()
	a := &app{addonBusy: map[string]bool{}}
	a.status.State = engine.StateUploading
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	require.False(t, a.reserveRestart(ctx, time.Millisecond), "an upload is under way")
	require.False(t, a.updating)

	a.status.State = engine.StateIdle
	require.True(t, a.reserveRestart(t.Context(), time.Millisecond))
	require.True(t, a.updating)
}
