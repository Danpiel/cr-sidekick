package crloot

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Danpiel/cr-sidekick/internal/addon"
)

// The addon was renamed from ChronicleCompanionForever to ChainReactionCompanion: Sidekick writes LootSync.lua into
// the folder that is installed and reads the SavedVariables file that folder's addon writes.
func TestRenamedAddonFolders(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	saved := func(account string) string { return filepath.Join(dir, "WTF", "Account", account, "SavedVariables") }
	write := func(path string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte("ChronicleCompanionForeverDB = {}\n"), 0o644))
	}
	oldDir := filepath.Join(dir, "Interface", "AddOns", addon.OldFolder)
	newDir := filepath.Join(dir, "Interface", "AddOns", addon.Folder)

	// Nothing installed: LootSync.lua would go under the new name, which does not exist, so nothing is written.
	require.Equal(t, filepath.Join(newDir, LootSyncFile), LootSyncPath(dir))
	written, err := WriteLootSync(dir, []byte("x"), "sum")
	require.NoError(t, err)
	require.False(t, written)

	// The old addon: its folder and its file; an account with only the new file still counts.
	require.NoError(t, os.MkdirAll(oldDir, 0o755))
	require.Equal(t, filepath.Join(oldDir, LootSyncFile), LootSyncPath(dir))
	write(filepath.Join(saved("A"), addon.OldFolder+".lua"))
	write(filepath.Join(saved("A"), addon.Folder+".lua"))
	write(filepath.Join(saved("B"), addon.Folder+".lua"))
	paths, ok := savedVariablesPaths(dir)
	require.True(t, ok)
	require.Equal(t, []string{filepath.Join(saved("A"), addon.OldFolder+".lua"), filepath.Join(saved("B"), addon.Folder+".lua")}, paths)

	// The renamed addon next to it (as right before Sidekick moves the old one away): the new name wins.
	require.NoError(t, os.MkdirAll(newDir, 0o755))
	require.Equal(t, filepath.Join(newDir, LootSyncFile), LootSyncPath(dir))
	write(filepath.Join(saved("C"), addon.OldFolder+".lua"))
	paths, ok = savedVariablesPaths(dir)
	require.True(t, ok)
	require.Equal(t, []string{
		filepath.Join(saved("A"), addon.Folder+".lua"),
		filepath.Join(saved("B"), addon.Folder+".lua"),
		filepath.Join(saved("C"), addon.OldFolder+".lua"), // not yet saved by the new addon: the old file has the data
	}, paths)
	written, err = WriteLootSync(dir, []byte("x"), "sum")
	require.NoError(t, err)
	require.True(t, written)
	require.FileExists(t, filepath.Join(newDir, LootSyncFile))
	require.NoFileExists(t, filepath.Join(oldDir, LootSyncFile))
}
