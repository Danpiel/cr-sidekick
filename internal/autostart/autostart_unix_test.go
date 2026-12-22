//go:build linux

package autostart

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTheOldEntryMovesToTheNewName(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	old := filepath.Join(cfg, "autostart", "chronicle-sidekick.desktop")
	now := filepath.Join(cfg, "autostart", "cr-sidekick.desktop")
	require.False(t, Enabled())
	require.NoError(t, os.MkdirAll(filepath.Dir(old), 0o755))
	require.NoError(t, os.WriteFile(old, []byte("[Desktop Entry]"), 0o644))
	require.True(t, Enabled(), "the old name counts until it is moved")
	require.NoError(t, Set(true, "/bin/cr-sidekick"))
	require.FileExists(t, now)
	require.NoFileExists(t, old)
	require.NoError(t, Set(false, ""))
	require.False(t, Enabled())
}
