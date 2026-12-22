package legacy

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

func TestMoveTree(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	from, to := filepath.Join(dir, "old"), filepath.Join(dir, "new")
	require.NoError(t, MoveTree(from, to), "nothing to move")
	require.NoDirExists(t, to)

	write(t, filepath.Join(from, "a", "1"), "one")
	require.NoError(t, MoveTree(from, to))
	require.NoDirExists(t, from)
	require.FileExists(t, filepath.Join(to, "a", "1"))

	// Both exist: they are merged, and a file both have stays where it is.
	write(t, filepath.Join(from, "a", "2"), "two")
	write(t, filepath.Join(from, "b", "3"), "three")
	require.NoError(t, MoveTree(from, to))
	require.NoDirExists(t, from)
	require.FileExists(t, filepath.Join(to, "a", "2"))
	require.FileExists(t, filepath.Join(to, "b", "3"))

	write(t, filepath.Join(from, "a", "1"), "another")
	write(t, filepath.Join(from, "c"), "sea")
	require.Error(t, MoveTree(from, to))
	require.FileExists(t, filepath.Join(from, "a", "1"))
	require.FileExists(t, filepath.Join(to, "c"), "the rest is moved")
	kept, err := os.ReadFile(filepath.Join(to, "a", "1"))
	require.NoError(t, err)
	require.Equal(t, "one", string(kept))
}

func TestArchivePath(t *testing.T) {
	t.Parallel()
	wow := filepath.Join(t.TempDir(), "_forever_")
	old := filepath.Join(wow, "ChronicleSidekick", "group", "x_CombatLog.txt")
	now := filepath.Join(wow, "CRSidekick", "group", "x_CombatLog.txt")
	outside := filepath.Join(wow, "Logs", "WoWCombatLog.txt")

	require.Equal(t, outside, ArchivePath(outside))
	_, ok := ArchiveInstall(outside)
	require.False(t, ok)
	install, ok := ArchiveInstall(old)
	require.True(t, ok)
	require.Equal(t, wow, install)

	require.Equal(t, now, ArchivePath(old), "gone: the present name")
	write(t, old, "log")
	require.Equal(t, old, ArchivePath(old), "not moved yet")
	require.Equal(t, old, ArchivePath(now), "could not be moved: found again")
	require.NoError(t, MoveArchives(wow))
	require.Equal(t, now, ArchivePath(old))
	require.Equal(t, now, ArchivePath(now))
	require.NoDirExists(t, filepath.Join(wow, "ChronicleSidekick"))
}

func TestMoveBackups(t *testing.T) {
	t.Parallel()
	wow := t.TempDir()
	write(t, filepath.Join(wow, "Interface", "ChronicleSidekick-Backup", "X-1-1", "X.toc"), "toc")
	require.NoError(t, MoveBackups(wow))
	require.FileExists(t, filepath.Join(wow, "Interface", BackupDir, "X-1-1", "X.toc"))
	require.NoDirExists(t, filepath.Join(wow, "Interface", "ChronicleSidekick-Backup"))
}
