package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Danpiel/cr-sidekick/internal/addon"
	"github.com/Danpiel/cr-sidekick/internal/crloot"
	"github.com/Danpiel/cr-sidekick/internal/store"
)

// Settings written before the game data switch existed keep only the switches that were off, so game data reads as
// on; turned off, it stays off.
func TestGameDataSwitchIsOnForOlderSettings(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "state.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"cr_features_off":["bank"],"language":"ru"}`), 0o644))
	st, err := store.Open(path)
	require.NoError(t, err)
	a := &app{store: st, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	want := crloot.AllFeatures()
	want.Bank = false
	require.Equal(t, want, a.lootFeatures())
	require.True(t, a.lootFeatures().GameData)

	a.SetFeature(crloot.FeatureGameData, false)
	reopened, err := store.Open(path)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{crloot.FeatureBank, crloot.FeatureGameData}, reopened.Get().CRFeaturesOff)
	require.False(t, (&app{store: reopened}).lootFeatures().GameData)
}

// The automatic update takes only folders with an older addon: not the current one, a development copy (a git
// checkout) or a folder without the addon.
func TestAddonUpdatesForTakesOnlyOlderInstalls(t *testing.T) {
	root := t.TempDir()
	install := func(name, version string, git bool) string {
		dir := filepath.Join(root, name)
		folder := addon.Dir(dir)
		require.NoError(t, os.MkdirAll(folder, 0o755))
		toc := "## Interface: 11507\n## Title: Chronicle Companion Forever\n## Version: " + version + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(folder, addon.Folder+".toc"), []byte(toc), 0o644))
		if git {
			require.NoError(t, os.MkdirAll(filepath.Join(folder, ".git"), 0o755))
		}
		return dir
	}
	old := install("old", "1.6.0", false)
	current := install("current", "1.7.0", false)
	dev := install("dev", "1.0.0", true)
	missing := filepath.Join(root, "missing")
	require.NoError(t, os.MkdirAll(missing, 0o755))

	got := addonUpdatesFor([]string{old, current, dev, missing}, addon.Release{Version: "1.7.0"})
	require.Equal(t, []string{old}, got)
	require.Empty(t, addonUpdatesFor([]string{old}, addon.Release{Version: "1.6.0"}))
}

// The addon under its old name, ChronicleCompanionForever, is updated like one under the new name; a development copy
// under either name keeps the folder out.
func TestAddonUpdatesForTakesTheOldName(t *testing.T) {
	root := t.TempDir()
	install := func(name, folder, version string, git bool) string {
		dir := filepath.Join(root, name)
		path := addon.FolderDir(dir, folder)
		require.NoError(t, os.MkdirAll(path, 0o755))
		toc := "## Interface: 16001\n## Version: " + version + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(path, folder+".toc"), []byte(toc), 0o644))
		if git {
			require.NoError(t, os.MkdirAll(filepath.Join(path, ".git"), 0o755))
		}
		return dir
	}
	old := install("old", addon.OldFolder, "1.8.0", false)
	mixed := install("mixed", addon.Folder, "1.8.5", false)
	install("mixed", addon.OldFolder, "1.0.0", true)
	require.Equal(t, []string{old}, addonUpdatesFor([]string{old, mixed}, addon.Release{Version: "1.9.0"}))
}
