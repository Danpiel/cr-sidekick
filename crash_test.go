package main

import (
	"bytes"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCrashCause(t *testing.T) {
	t.Parallel()
	require.Equal(t, "panic: runtime error: invalid memory address or nil pointer dereference",
		crashCause([]byte("\npanic: runtime error: invalid memory address or nil pointer dereference\n[signal 0xc0000005]\n\ngoroutine 1 [running]:\n")))
	require.Equal(t, "fatal error: concurrent map writes", crashCause([]byte("fatal error: concurrent map writes\n")))
	require.Empty(t, crashCause([]byte(" \n\n")))
	require.Len(t, crashCause([]byte(strings.Repeat("x", 500))), 300)
}

// The previous run's trace is reported and kept aside, and crash.log starts empty for this run.
func TestSetupCrashLogReportsThePreviousCrash(t *testing.T) {
	// Not parallel: SetCrashOutput is process-wide.
	dir := t.TempDir()
	// After TempDir, so it runs before the folder is removed: the runtime holds crash.log open.
	t.Cleanup(func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) })
	trace := "panic: boom\n\ngoroutine 7 [running]:\nmain.main()\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, crashLogName), []byte(trace), 0o600))
	var log bytes.Buffer
	setupCrashLog(dir, slog.New(slog.NewTextHandler(&log, nil)))

	require.Contains(t, log.String(), "the previous run crashed")
	require.Contains(t, log.String(), `cause="panic: boom"`)
	prev, err := os.ReadFile(filepath.Join(dir, previousCrashLogName))
	require.NoError(t, err)
	require.Equal(t, trace, string(prev))
	now, err := os.ReadFile(filepath.Join(dir, crashLogName))
	require.NoError(t, err)
	require.Empty(t, now)
}

// A clean previous run (an empty crash.log, or none) is not reported.
func TestSetupCrashLogQuietAfterACleanRun(t *testing.T) {
	dir := t.TempDir()
	// After TempDir, so it runs before the folder is removed: the runtime holds crash.log open.
	t.Cleanup(func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) })
	var log bytes.Buffer
	setupCrashLog(dir, slog.New(slog.NewTextHandler(&log, nil)))
	setupCrashLog(dir, slog.New(slog.NewTextHandler(&log, nil)))
	require.Empty(t, log.String())
	_, err := os.Stat(filepath.Join(dir, previousCrashLogName))
	require.ErrorIs(t, err, os.ErrNotExist)
}

// The first reason to quit is the one logged.
func TestStopLogsTheFirstReason(t *testing.T) {
	t.Parallel()
	var log bytes.Buffer
	cancelled := 0
	a := &app{logger: slog.New(slog.NewTextHandler(&log, nil)), cancel: func() { cancelled++ }}
	a.stop("tray menu: Quit")
	a.stop("signal")
	require.Equal(t, 1, strings.Count(log.String(), "quitting"))
	require.Contains(t, log.String(), `reason="tray menu: Quit"`)
	require.Equal(t, 2, cancelled)
	(&app{}).stop("no logger, no cancel") // must not panic
}

// A panic in a goroutine lands in crash.log, and the next start reports it.
func TestCrashLogKeepsAGoroutinePanic(t *testing.T) {
	if dir := os.Getenv("SIDEKICK_CRASH_HELPER_DIR"); dir != "" {
		setupCrashLog(dir, slog.New(slog.DiscardHandler))
		go func() {
			var m map[string]int
			m["boom"]++ // a nil map write: a runtime panic, as a bug would cause
		}()
		select {} // the panic ends the process
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashLogKeepsAGoroutinePanic$")
	cmd.Env = append(os.Environ(), "SIDEKICK_CRASH_HELPER_DIR="+dir)
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "the helper must crash: %s", out)

	trace, err := os.ReadFile(filepath.Join(dir, crashLogName))
	require.NoError(t, err)
	require.Contains(t, string(trace), "panic: assignment to entry in nil map")

	var log bytes.Buffer
	setupCrashLog(dir, slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { _ = debug.SetCrashOutput(nil, debug.CrashOptions{}) })
	require.Contains(t, log.String(), `cause="panic: assignment to entry in nil map"`)
}
