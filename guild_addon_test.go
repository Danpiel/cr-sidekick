package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Danpiel/cr-sidekick/internal/addon"
)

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
