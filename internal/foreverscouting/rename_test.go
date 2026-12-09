package foreverscouting_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Danpiel/cr-sidekick/internal/addon"
	"github.com/Danpiel/cr-sidekick/internal/foreverscouting"
)

// The renamed addon saves ChainReactionCompanion.lua: Build takes it over the old addon's file, which stays behind
// after the rename, and takes the old file while only the old addon is installed.
func TestBuildReadsTheInstalledAddonsFile(t *testing.T) {
	root := t.TempDir()
	saved := filepath.Join(root, "WTF", "Account", "A", "SavedVariables")
	require.NoError(t, os.MkdirAll(saved, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(saved, addon.OldFolder+".lua"),
		[]byte(`ChronicleCompanionForeverDB = { collections = { "old" } }`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(saved, addon.Folder+".lua"),
		[]byte(`ChronicleCompanionForeverDB = { collections = { "new" } }`), 0o600))

	build := func() foreverscouting.Source {
		t.Helper()
		envelope, warnings, err := foreverscouting.Build(root)
		require.NoError(t, err)
		require.Empty(t, warnings)
		require.Len(t, envelope.Sources, 1)
		return envelope.Sources[0]
	}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "Interface", "AddOns", addon.OldFolder), 0o755))
	got := build()
	require.Equal(t, "WTF/Account/A/SavedVariables/ChronicleCompanionForever.lua", got.Source)
	require.Equal(t, `{ "old" }`, got.CollectionsLua)

	require.NoError(t, os.MkdirAll(filepath.Join(root, "Interface", "AddOns", addon.Folder), 0o755))
	got = build()
	require.Equal(t, "WTF/Account/A/SavedVariables/ChainReactionCompanion.lua", got.Source)
	require.Equal(t, `{ "new" }`, got.CollectionsLua)
}
