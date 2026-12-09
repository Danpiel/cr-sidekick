package addon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func pkg(t *testing.T, version string, zipped []byte) *Package {
	t.Helper()
	p, err := newPackage(Release{Version: version, ZipURL: "zip"}, zipped)
	require.NoError(t, err)
	return p
}

// The renamed addon goes in as ChainReactionCompanion and the old folder moves to the backups, so the game never
// loads both.
func TestInstallRenamedAddonOverTheOldFolder(t *testing.T) {
	t.Parallel()
	dir := wowInstall(t, "")
	putAddon(t, dir, OldFolder, "1.8.0")

	p := pkg(t, "1.9.0", releaseZip(t, "1.9.0"))
	require.Equal(t, Folder, p.Folder)
	require.NoError(t, p.Install(dir))

	got, ok := Find(dir)
	require.True(t, ok)
	require.Equal(t, Installed{Version: "1.9.0", Dir: Dir(dir), Folder: Folder}, got)
	require.Equal(t, []string{Folder, "OtherAddon"}, listDir(t, filepath.Join(dir, "Interface", "AddOns")))
	backups := listDir(t, filepath.Join(dir, "Interface", BackupFolder))
	require.Len(t, backups, 1)
	require.True(t, strings.HasPrefix(backups[0], OldFolder+"-1.8.0-"), backups)
	require.FileExists(t, filepath.Join(dir, "Interface", BackupFolder, backups[0], OldFolder+".toc"))
}

// A folder left under each name (installed by hand) is moved aside too.
func TestInstallMovesBothNamesAside(t *testing.T) {
	t.Parallel()
	dir := wowInstall(t, "1.8.5")
	putAddon(t, dir, OldFolder, "1.8.0")
	require.NoError(t, pkg(t, "1.9.0", releaseZip(t, "1.9.0")).Install(dir))
	require.Equal(t, []string{Folder, "OtherAddon"}, listDir(t, filepath.Join(dir, "Interface", "AddOns")))
	backups := listDir(t, filepath.Join(dir, "Interface", BackupFolder))
	require.Len(t, backups, 2)
	require.True(t, strings.HasPrefix(backups[0], Folder+"-1.8.5-"), backups)
	require.True(t, strings.HasPrefix(backups[1], OldFolder+"-1.8.0-"), backups)
}

// A zip from before the rename installs under its own name: the game wants the folder named as its .toc.
func TestInstallOldNameZip(t *testing.T) {
	t.Parallel()
	dir := wowInstall(t, "")
	p := pkg(t, "1.8.0", folderZip(t, OldFolder, "1.8.0"))
	require.Equal(t, OldFolder, p.Folder)
	require.NoError(t, p.Install(dir))
	got, ok := Find(dir)
	require.True(t, ok)
	require.Equal(t, Installed{Version: "1.8.0", Dir: FolderDir(dir, OldFolder), Folder: OldFolder}, got)

	// A zip with the old top folder but the new .toc name is not a release.
	_, err := newPackage(Release{}, makeZip(t, zipEntry{name: OldFolder + "/" + Folder + ".toc", body: toc("1")}))
	require.ErrorIs(t, err, ErrBadZip)
}

// A development copy under the other name stops the install: moving it would break the developer's link or
// checkout, and keeping it would load the addon twice.
func TestInstallRefusesDevCopyUnderTheOtherName(t *testing.T) {
	t.Parallel()
	dir := wowInstall(t, "")
	putAddon(t, dir, OldFolder, "1.8.0")
	require.NoError(t, os.Mkdir(filepath.Join(FolderDir(dir, OldFolder), ".git"), 0o755))
	putAddon(t, dir, Folder, "1.8.5")

	got, _ := Find(dir)
	require.Equal(t, Folder, got.Folder)
	require.True(t, got.Dev, "the old name's checkout counts")
	require.ErrorIs(t, pkg(t, "1.9.0", releaseZip(t, "1.9.0")).Install(dir), ErrDevFolder)
	require.Equal(t, []string{Folder, OldFolder, "OtherAddon"}, listDir(t, filepath.Join(dir, "Interface", "AddOns")))
}

func TestParseTOC(t *testing.T) {
	t.Parallel()
	got := ParseTOC(strings.NewReader("\xef\xbb\xbf## Interface: 16001\r\n## Version: 1.9.0\r\n" +
		"## SavedVariables: ChronicleCompanionForeverDB\r\n## Dependencies: Blizzard_A, Blizzard_B\r\n" +
		"# a comment\r\n##no colon\r\n\r\nLibs\\LibStub\\LibStub.lua\r\n  Core.lua  \r\nUI/Main.XML\r\n"))
	require.Equal(t, TOC{
		Version: "1.9.0",
		Files:   []string{"libs/libstub/libstub.lua", "core.lua", "ui/main.xml"},
		Load:    map[string]string{"savedvariables": "chroniclecompanionforeverdb", "dependencies": "blizzard_a,blizzard_b"},
	}, got)
}

func TestTOCSameLoad(t *testing.T) {
	t.Parallel()
	base := "## Interface: 16001\n## Title: A\n## Version: 1.8.0\n## SavedVariables: DB\n\nLibs\\L.lua\nCore.lua\nUI.lua\n"
	parse := func(s string) TOC { return ParseTOC(strings.NewReader(s)) }
	for name, other := range map[string]string{
		"metadata only":       "## Interface: 16002\n## Title: B\n## Version: 1.9.0\n## Notes: new\n## SavedVariables: DB\n\nLibs\\L.lua\nCore.lua\nUI.lua\n",
		"slashes and case":    base + "\n",
		"spacing in a value":  strings.Replace(base, "## SavedVariables: DB", "##SavedVariables :  DB ", 1),
		"comments and blanks": strings.Replace(base, "Core.lua", "# load the core\n\nCore.lua", 1),
	} {
		require.True(t, parse(base).SameLoad(parse(other)), name)
	}
	require.True(t, parse(base).SameLoad(parse(strings.Replace(base, `Libs\L.lua`, "libs/l.LUA", 1))))
	for name, other := range map[string]string{
		"a new file":        base + "New.lua\n",
		"a file less":       strings.Replace(base, "UI.lua\n", "", 1),
		"another order":     strings.Replace(base, "Core.lua\nUI.lua", "UI.lua\nCore.lua", 1),
		"saved variables":   strings.Replace(base, "## SavedVariables: DB", "## SavedVariables: DB, DB2", 1),
		"a dependency":      base + "## Dependencies: Other\n",
		"load on demand":    base + "## LoadOnDemand: 1\n",
		"per character too": base + "## SavedVariablesPerCharacter: CharDB\n",
	} {
		require.False(t, parse(base).SameLoad(parse(other)), name)
	}
}

// plannedInstall is a WoW folder with version 1.8.0 installed whole: the .toc and the files releaseZip has.
func plannedInstall(t *testing.T, folder string) string {
	t.Helper()
	dir := wowInstall(t, "")
	require.NoError(t, pkg(t, "1.8.0", folderZip(t, folder, "1.8.0")).Install(dir))
	require.NoError(t, os.WriteFile(filepath.Join(FolderDir(dir, folder), "LootSync.lua"), []byte("-- written by Sidekick\n"), 0o644))
	return dir
}

func TestPlanFor(t *testing.T) {
	t.Parallel()
	same := pkg(t, "1.9.0", releaseZip(t, "1.9.0"))

	// Game closed: an older addon is installed now; nothing else is touched.
	require.Equal(t, InstallNow, same.PlanFor(plannedInstall(t, Folder), false))
	require.Equal(t, Skip, same.PlanFor(wowInstall(t, ""), false), "no addon")
	require.Equal(t, Skip, same.PlanFor(wowInstall(t, "1.9.0"), false), "current")
	require.Equal(t, Skip, same.PlanFor(wowInstall(t, "2.0.0"), true), "newer")
	dev := plannedInstall(t, Folder)
	require.NoError(t, os.Mkdir(filepath.Join(Dir(dev), ".git"), 0o755))
	require.Equal(t, Skip, same.PlanFor(dev, false), "a development copy")
	require.Equal(t, Skip, same.PlanFor(dev, true), "a development copy")

	// Game running: now when the next /reload loads the new version whole.
	require.Equal(t, InstallNow, same.PlanFor(plannedInstall(t, Folder), true), "the same .toc and files")
	require.True(t, same.Reloadable(plannedInstall(t, Folder)))

	// Otherwise once the game closes.
	newFile := pkg(t, "1.9.0", makeZip(t,
		zipEntry{name: Folder + "/" + Folder + ".toc", body: toc("1.9.0") + "New.lua\n"},
		zipEntry{name: Folder + "/ChainReactionCompanion.lua", body: "x"},
		zipEntry{name: Folder + "/New.lua", body: "x"},
	))
	require.Equal(t, InstallAtExit, newFile.PlanFor(plannedInstall(t, Folder), true), "a new file in the .toc")
	require.Equal(t, InstallNow, newFile.PlanFor(plannedInstall(t, Folder), false))

	newMedia := pkg(t, "1.9.0", makeZip(t,
		zipEntry{name: Folder + "/" + Folder + ".toc", body: toc("1.9.0")},
		zipEntry{name: Folder + "/ChainReactionCompanion.lua", body: "x"},
		zipEntry{name: Folder + "/Media/new.tga", body: "x"},
	))
	require.Equal(t, InstallAtExit, newMedia.PlanFor(plannedInstall(t, Folder), true), "a new file outside the .toc")

	saved := pkg(t, "1.9.0", makeZip(t,
		zipEntry{name: Folder + "/" + Folder + ".toc", body: "## Version: 1.9.0\n## SavedVariables: X\nChainReactionCompanion.lua\n"},
		zipEntry{name: Folder + "/ChainReactionCompanion.lua", body: "x"},
	))
	require.Equal(t, InstallAtExit, saved.PlanFor(plannedInstall(t, Folder), true), "new SavedVariables")

	require.Equal(t, InstallAtExit, same.PlanFor(plannedInstall(t, OldFolder), true), "the rename needs a restart")
	require.Equal(t, InstallNow, same.PlanFor(plannedInstall(t, OldFolder), false))

	both := plannedInstall(t, Folder)
	putAddon(t, both, OldFolder, "1.8.0")
	require.Equal(t, InstallAtExit, same.PlanFor(both, true), "the old folder goes away, which the running game notices")
}

// account makes an account's SavedVariables folder with the given files and their contents.
func account(t *testing.T, dir, name string, files map[string]string) string {
	t.Helper()
	saved := filepath.Join(dir, "WTF", "Account", name, "SavedVariables")
	require.NoError(t, os.MkdirAll(saved, 0o755))
	for file, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(saved, file), []byte(body), 0o644))
	}
	return saved
}

func TestMigrateSavedVariables(t *testing.T) {
	t.Parallel()
	dir := wowInstall(t, "")
	putAddon(t, dir, OldFolder, "1.8.0")
	fresh := account(t, dir, "FRESH", map[string]string{OldFolder + ".lua": "old", OldFolder + ".lua.bak": "older", "Other.lua": "x"})
	stamp := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	require.NoError(t, os.Chtimes(filepath.Join(fresh, OldFolder+".lua"), stamp, stamp))
	done := account(t, dir, "DONE", map[string]string{OldFolder + ".lua": "stale", Folder + ".lua": "the new addon's"})
	noBak := account(t, dir, "NOBAK", map[string]string{OldFolder + ".lua": "only"})
	empty := account(t, dir, "EMPTY", nil)

	// Nothing while the renamed addon is not installed: the old one still saves into the old file.
	wrote, err := MigrateSavedVariables(dir)
	require.NoError(t, err)
	require.Empty(t, wrote)
	require.NoFileExists(t, filepath.Join(fresh, Folder+".lua"))

	putAddon(t, dir, Folder, "1.9.0")
	wrote, err = MigrateSavedVariables(dir)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{
		filepath.Join(fresh, Folder+".lua.bak"), filepath.Join(fresh, Folder+".lua"), filepath.Join(noBak, Folder+".lua"),
	}, wrote)
	read := func(path string) string {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		return string(b)
	}
	require.Equal(t, "old", read(filepath.Join(fresh, Folder+".lua")))
	require.Equal(t, "older", read(filepath.Join(fresh, Folder+".lua.bak")))
	require.Equal(t, "old", read(filepath.Join(fresh, OldFolder+".lua")), "the old file stays")
	info, err := os.Stat(filepath.Join(fresh, Folder+".lua"))
	require.NoError(t, err)
	require.True(t, info.ModTime().Equal(stamp), "the copy keeps the time")
	require.Equal(t, "the new addon's", read(filepath.Join(done, Folder+".lua")), "never overwritten")
	require.NoFileExists(t, filepath.Join(done, Folder+".lua.bak"))
	require.Equal(t, "only", read(filepath.Join(noBak, Folder+".lua")))
	require.Equal(t, []string(nil), listDirOrNil(t, empty))
	require.Equal(t, []string{"ChainReactionCompanion.lua", "ChainReactionCompanion.lua.bak", "ChronicleCompanionForever.lua",
		"ChronicleCompanionForever.lua.bak", "Other.lua"}, listDir(t, fresh), "no temporary file left")

	// Once done, a later call copies nothing, even when the old file changes.
	require.NoError(t, os.WriteFile(filepath.Join(fresh, OldFolder+".lua"), []byte("changed"), 0o644))
	wrote, err = MigrateSavedVariables(dir)
	require.NoError(t, err)
	require.Empty(t, wrote)
	require.Equal(t, "old", read(filepath.Join(fresh, Folder+".lua")))

	// A WoW folder without accounts is fine.
	_, err = MigrateSavedVariables(wowInstall(t, "1.9.0"))
	require.NoError(t, err)
}

func listDirOrNil(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestSavedVariablesFiles(t *testing.T) {
	t.Parallel()
	require.Equal(t, []string{Folder + ".lua", OldFolder + ".lua"}, SavedVariablesFiles(wowInstall(t, "")), "no addon: the new name first")
	require.Equal(t, []string{Folder + ".lua", OldFolder + ".lua"}, SavedVariablesFiles(wowInstall(t, "1.9.0")))
	old := wowInstall(t, "")
	putAddon(t, old, OldFolder, "1.8.0")
	require.Equal(t, []string{OldFolder + ".lua", Folder + ".lua"}, SavedVariablesFiles(old), "the old addon saves under the old name")
}
