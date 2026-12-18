package wowdir_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Danpiel/cr-sidekick/internal/logformat"
	"github.com/Danpiel/cr-sidekick/internal/tenant"
	"github.com/Danpiel/cr-sidekick/internal/wowdir"
)

// fakeInstall builds <root>/<flavor>/.flavor.info and returns the root.
func fakeInstall(t *testing.T, flavors ...string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "World of Warcraft")
	for _, f := range flavors {
		require.NoError(t, os.MkdirAll(filepath.Join(root, f, "Logs"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, f, ".flavor.info"), []byte("Product Flavor!STRING:0:\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, f, "Wow.exe"), nil, 0o644))
	}
	// Noise that must not be treated as a flavor.
	require.NoError(t, os.MkdirAll(filepath.Join(root, "_unrelated_"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "Data"), 0o755))
	return root
}

func TestDetect(t *testing.T) {
	t.Parallel()
	root := fakeInstall(t, "_classic_beta_")
	got := wowdir.Detect([]string{filepath.Join(t.TempDir(), "missing"), root}, tenant.DefaultLayout)
	require.Len(t, got, 1)
	require.Equal(t, "_classic_beta_", got[0].Flavor)
	require.Equal(t, filepath.Join(root, "_classic_beta_", "Logs"), got[0].LogDir)
}

func TestDetectsClassic1142FromBuildInfo(t *testing.T) {
	t.Parallel()
	root := fakeInstall(t, "_classic_era_")
	buildInfo := `Branch!STRING:0|Active!DEC:1|Version!STRING:0|Product!STRING:0
main|1|2.4.3.8606|wow_classic
main|1|1.14.2.42597|wow_classic_era
`
	require.NoError(t, os.WriteFile(filepath.Join(root, ".build.info"), []byte(buildInfo), 0o644))
	hermesConfig := filepath.Join(filepath.Dir(root), "Hermes", "HermesProxy.config")
	require.NoError(t, os.MkdirAll(filepath.Dir(hermesConfig), 0o755))
	require.NoError(t, os.WriteFile(hermesConfig, []byte(`<add key="ServerAddress" value="login2.twinstar-wow.com:3724" />`), 0o644))

	got := wowdir.Detect([]string{root}, tenant.DefaultLayout)
	require.Len(t, got, 1)
	require.Equal(t, logformat.LogFormatHermesproxy1142Cc, got[0].DetectedLogFormat)
	require.Equal(t, "Kronos", got[0].Flavor)
	require.Equal(t, "login2.twinstar-wow.com", got[0].Realmlist)
	require.Equal(t, "https://kronos.chronicleclassic.com", got[0].BaseURL)
}

func TestDoesNotGuessClassicFormatFromFlavorMarker(t *testing.T) {
	t.Parallel()
	root := fakeInstall(t, "_classic_era_")

	got := wowdir.Detect([]string{root}, tenant.DefaultLayout)
	require.Len(t, got, 1)
	require.Empty(t, got[0].DetectedLogFormat)
}

func TestResolve(t *testing.T) {
	t.Parallel()
	// The flavor folder name must never matter.
	root := fakeInstall(t, "_renamed_at_launch_")
	flavor := filepath.Join(root, "_renamed_at_launch_")
	app := filepath.Join(flavor, "World of Warcraft.app")
	require.NoError(t, os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755))

	for name, path := range map[string]string{
		"install root": root,
		"flavor dir":   flavor,
		"logs dir":     filepath.Join(flavor, "Logs"),
		"exe":          filepath.Join(flavor, "Wow.exe"),
		"app bundle":   app,
		"inside app":   filepath.Join(app, "Contents", "MacOS"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := wowdir.Resolve(path, tenant.DefaultLayout)
			require.NoError(t, err)
			require.Len(t, got, 1)
			require.Equal(t, flavor, got[0].Dir)
			require.Equal(t, filepath.Join(flavor, "Logs"), got[0].LogDir)
		})
	}
}

func TestResolveNotFound(t *testing.T) {
	t.Parallel()
	_, err := wowdir.Resolve(t.TempDir(), tenant.DefaultLayout)
	require.ErrorIs(t, err, wowdir.ErrNotFound)
	_, err = wowdir.Resolve(filepath.Join(t.TempDir(), "nope"), tenant.DefaultLayout)
	require.Error(t, err)
}

func TestResolveLegacyClients(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		realmlist  string
		wantRealm  string
		wantTenant string
		wantFormat logformat.LogFormat
		localized  bool
	}{
		{name: "octo ptr", realmlist: ` set realmlist "192.168.1.214"`, wantRealm: "192.168.1.214", wantTenant: "https://octoptr.chronicleclassic.com", wantFormat: logformat.LogFormat112aCcAddon},
		{name: "octo hostname", realmlist: `SET realmlist "play.octowow.st"`, wantRealm: "play.octowow.st", wantTenant: "https://octo.chronicleclassic.com", wantFormat: logformat.LogFormat112aCcAddon},
		{name: "octo ip", realmlist: "set realmlist 185.165.170.6", wantRealm: "185.165.170.6", wantTenant: "https://octo.chronicleclassic.com", wantFormat: logformat.LogFormat112aCcAddon},
		{name: "capy", realmlist: "set realmlist apac.capycraft.io", wantRealm: "apac.capycraft.io", wantTenant: "https://capy.chronicleclassic.com", wantFormat: logformat.LogFormat112aCcAddon},
		{name: "vanilla plus", realmlist: "set realmlist logon.vanillaplus.org", wantRealm: "logon.vanillaplus.org", wantTenant: "https://vanillaplus.chronicleclassic.com", wantFormat: logformat.LogFormat112aCcAddon},
		{name: "kronos", realmlist: "set realmlist login3.twinstar-wow.com", wantRealm: "login3.twinstar-wow.com", wantTenant: "https://kronos.chronicleclassic.com", wantFormat: logformat.LogFormat112aCcAddon},
		{name: "moonwell", realmlist: "set realmlist login.moonwell.su", wantRealm: "login.moonwell.su", wantTenant: "https://moonwell.chronicleclassic.com", wantFormat: logformat.LogFormat243CcAddon},
		{name: "crusader storm", realmlist: "set realmlist crusader-storm.com", wantRealm: "crusader-storm.com", wantTenant: "https://crusader-storm.chronicleclassic.com", wantFormat: logformat.LogFormat243CcAddon},
		{name: "chromiecraft localized", realmlist: "set realmlist logon.chromiecraft.com", wantRealm: "logon.chromiecraft.com", wantTenant: "https://chromie.chronicleclassic.com", wantFormat: logformat.LogFormat335aCcAddon, localized: true},
		{name: "warmane with port", realmlist: "set realmlist logon.warmane.com:3724", wantRealm: "logon.warmane.com", wantTenant: "https://warmane.chronicleclassic.com", wantFormat: logformat.LogFormat335aCcAddon, localized: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := filepath.Join(t.TempDir(), "WoW")
			realmPath := filepath.Join(root, "realmlist.wtf")
			if tt.localized {
				realmPath = filepath.Join(root, "Data", "enUS", "realmlist.wtf")
			}
			require.NoError(t, os.MkdirAll(filepath.Dir(realmPath), 0o755))
			require.NoError(t, os.WriteFile(realmPath, []byte("# comment\n"+tt.realmlist+"\n"), 0o644))

			got, err := wowdir.Resolve(root, tenant.DefaultLayout)
			require.NoError(t, err)
			require.Len(t, got, 1)
			require.Equal(t, tt.wantRealm, got[0].Realmlist)
			require.Equal(t, tt.wantFormat, got[0].DetectedLogFormat)
			require.Equal(t, tt.wantTenant, got[0].BaseURL)
			require.Contains(t, got[0].LogGlobs, filepath.Join(root, "Logs", "WoWCombatLog.txt"))
			require.Contains(t, got[0].LogGlobs, filepath.Join(root, "CustomData", "Chronicle_*.txt"))
		})
	}
}

func TestResolveRejectsUnknownRealm(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "realmlist.wtf"), []byte("set realmlist unknown.example\n"), 0o644))
	_, err := wowdir.Resolve(root, tenant.DefaultLayout)
	require.ErrorIs(t, err, wowdir.ErrUnsupportedRealm)
	var unsupported *wowdir.UnsupportedRealmError
	require.ErrorAs(t, err, &unsupported)
	require.Equal(t, "unknown.example", unsupported.Host)
}

func TestDetectsForeverProduct(t *testing.T) {
	t.Parallel()
	for _, flavor := range []string{"_forever_", "_renamed_forever_"} {
		t.Run(flavor, func(t *testing.T) {
			root := fakeInstall(t, flavor)
			dir := filepath.Join(root, flavor)
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".flavor.info"), []byte("Product Flavor!STRING:0:\r\nwowf\r\n"), 0o644))
			// A neighboring Hermes client must not override Forever's product.
			require.NoError(t, os.WriteFile(filepath.Join(root, ".build.info"), []byte("Version!STRING:0|Product!STRING:0\n1.14.2.42597|wow_classic_era\n"), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(root, "HermesProxy.config"), []byte(`<add key="ServerAddress" value="login2.twinstar-wow.com" />`), 0o644))

			got := wowdir.Detect([]string{root, dir}, tenant.DefaultLayout)
			require.Len(t, got, 1)
			require.Equal(t, tenant.ForeverBaseURL, got[0].BaseURL)
			require.Equal(t, logformat.LogFormatV22Cleu, got[0].DetectedLogFormat)
			require.Empty(t, got[0].Realmlist)
			require.Equal(t, wowdir.WoWCombatLogGlobs(dir), got[0].LogGlobs)

			for _, path := range []string{root, dir, filepath.Join(dir, "Logs"), filepath.Join(dir, "Wow.exe")} {
				resolved, err := wowdir.Resolve(path, tenant.DefaultLayout)
				require.NoError(t, err)
				require.Equal(t, got, resolved)
			}
		})
	}
}

// writeFlavor makes <root>/<flavor> a Blizzard flavor folder of product.
func writeFlavor(t *testing.T, root, flavor, product string) string {
	t.Helper()
	dir := filepath.Join(root, flavor)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "Logs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".flavor.info"), []byte("Product Flavor!STRING:0:\r\n"+product+"\r\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Wow.exe"), nil, 0o644))
	return dir
}

func TestSkipsOtherBlizzardProducts(t *testing.T) {
	t.Parallel()
	// One Battle.net folder with Forever beside retail, modern classic, beta,
	// PTR and another Blizzard game: only Forever is a Sidekick client.
	root := filepath.Join(t.TempDir(), "World of Warcraft")
	forever := writeFlavor(t, root, "_forever_", "wowf")
	others := map[string]string{
		"_retail_":       "wow",
		"_classic_":      "wow_classic",
		"_classic_era_":  "wow_classic_era",
		"_beta_":         "wow_beta",
		"_ptr_":          "wowt",
		"_classic_ptr_":  "wow_classic_ptr",
		"_anniversary_":  "wow_anniversary",
		"_warcraft_iii_": "w3",
	}
	for flavor, product := range others {
		writeFlavor(t, root, flavor, product)
	}

	got := wowdir.Detect([]string{root}, tenant.DefaultLayout)
	require.Len(t, got, 1)
	require.Equal(t, forever, got[0].Dir)
	require.Equal(t, tenant.ForeverBaseURL, got[0].BaseURL)

	resolved, err := wowdir.Resolve(root, tenant.DefaultLayout)
	require.NoError(t, err)
	require.Equal(t, got, resolved)
	for flavor := range others {
		_, err := wowdir.Resolve(filepath.Join(root, flavor), tenant.DefaultLayout)
		require.ErrorIs(t, err, wowdir.ErrNotFound, flavor)
	}
}

func TestKeepsHermesClassicEraProduct(t *testing.T) {
	t.Parallel()
	// The 1.14.2 classic era client behind HermesProxy names its product too.
	root := filepath.Join(t.TempDir(), "World of Warcraft")
	dir := writeFlavor(t, root, "_classic_era_", "wow_classic_era")
	require.NoError(t, os.WriteFile(filepath.Join(root, ".build.info"), []byte("Version!STRING:0|Product!STRING:0\n1.14.2.42597|wow_classic_era\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "HermesProxy.config"), []byte(`<add key="ServerAddress" value="login2.twinstar-wow.com:3724" />`), 0o644))

	got := wowdir.Detect([]string{root}, tenant.DefaultLayout)
	require.Len(t, got, 1)
	require.Equal(t, dir, got[0].Dir)
	require.Equal(t, logformat.LogFormatHermesproxy1142Cc, got[0].DetectedLogFormat)
	require.Equal(t, "Kronos", got[0].Flavor)
}

func TestDetectDropsRepeatedInstalls(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "World of Warcraft")
	dir := writeFlavor(t, root, "_forever_", "wowf")
	// The same install reached from its folder, its parent and a repeat.
	got := wowdir.Detect([]string{root, dir, root + string(filepath.Separator), dir}, tenant.DefaultLayout)
	require.Len(t, got, 1)
	require.Equal(t, dir, got[0].Dir)
}

func TestStandardRoots(t *testing.T) {
	t.Parallel()
	roots := wowdir.StandardRoots()
	seen := map[string]bool{}
	for _, root := range roots {
		require.NotEmpty(t, root)
		require.Equal(t, filepath.Clean(root), root)
		require.False(t, seen[root], "repeated root %s", root)
		seen[root] = true
	}
	// Cached: a second call answers the same.
	require.Equal(t, roots, wowdir.StandardRoots())
}

func TestForeverVersion(t *testing.T) {
	t.Parallel()
	// The Battle.net .build.info beside the flavor folders, as WoW Forever's
	// launcher writes it (with CRLF endings): one row per product.
	const buildInfo = "Branch!STRING:0|Active!DEC:1|Build Key!HEX:16|Version!STRING:0|KeyRing!HEX:16|Product!STRING:0\r\n" +
		"eu|1|8974db196b2e67b4609f41ce1a88f552|11.0.7.58046||wow\r\n" +
		"eu|0|00000000000000000000000000000000|1.59.0.70000||wowf\r\n" +
		"eu|1|8974db196b2e67b4609f41ce1a88f552|1.60.1.71542||wowf\r\n"
	root := filepath.Join(t.TempDir(), "World of Warcraft")
	forever := writeFlavor(t, root, "_forever_", "wowf")
	retail := writeFlavor(t, root, "_retail_", "wow")
	unnamed := writeFlavor(t, root, "_unnamed_", "")
	require.NoError(t, os.WriteFile(filepath.Join(root, ".build.info"), []byte(buildInfo), 0o644))

	version, ok := wowdir.ForeverVersion(forever)
	require.True(t, ok)
	require.Equal(t, "1.60.1.71542", version, "the active wowf row")
	for _, dir := range []string{retail, unnamed, root, t.TempDir()} {
		_, ok := wowdir.ForeverVersion(dir)
		require.False(t, ok, "%s is not WoW Forever", dir)
	}

	// Without a wowf row, or without a Product column, the version is unknown.
	require.NoError(t, os.WriteFile(filepath.Join(root, ".build.info"), []byte("Active!DEC:1|Version!STRING:0|Product!STRING:0\n1|11.0.7.58046|wow\n"), 0o644))
	_, ok = wowdir.ForeverVersion(forever)
	require.False(t, ok)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".build.info"), []byte("Active!DEC:1|Version!STRING:0\n1|1.60.1.71542\n"), 0o644))
	_, ok = wowdir.ForeverVersion(forever)
	require.False(t, ok)

	// A .build.info in the flavor folder itself counts too.
	require.NoError(t, os.WriteFile(filepath.Join(forever, ".build.info"), []byte("Version!STRING:0|Product!STRING:0\n1.61.0.72000|wowf\n"), 0o644))
	version, ok = wowdir.ForeverVersion(forever)
	require.True(t, ok)
	require.Equal(t, "1.61.0.72000", version)
}
