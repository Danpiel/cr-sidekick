package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"

	"github.com/Danpiel/cr-sidekick/internal/crloot"
	"github.com/Danpiel/cr-sidekick/internal/engine"
	"github.com/Danpiel/cr-sidekick/internal/flogs"
	"github.com/Danpiel/cr-sidekick/internal/i18n"
	"github.com/Danpiel/cr-sidekick/internal/inspection"
	"github.com/Danpiel/cr-sidekick/internal/logformat"
	"github.com/Danpiel/cr-sidekick/internal/sidekick"
	"github.com/Danpiel/cr-sidekick/internal/store"
	"github.com/Danpiel/cr-sidekick/internal/tenant"
	"github.com/Danpiel/cr-sidekick/internal/ui"
	"github.com/Danpiel/cr-sidekick/internal/wcl"
	"github.com/Danpiel/cr-sidekick/internal/wowdir"
)

func TestEnsureStartAtLoginDefaultAppliesOnce(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "state.json")
	st, err := store.Open(path)
	require.NoError(t, err)

	calls := 0
	set := func(enabled bool, exe string) error {
		calls++
		require.True(t, enabled)
		require.Equal(t, "/opt/CR Sidekick", exe)
		return nil
	}
	executable := func() (string, error) { return "/opt/CR Sidekick", nil }

	require.NoError(t, ensureStartAtLoginDefault(st, true, executable, set))
	require.True(t, st.Get().StartAtLoginInitialized)
	require.Equal(t, 1, calls)

	require.NoError(t, ensureStartAtLoginDefault(st, true, executable, set))
	require.Equal(t, 1, calls)

	again, err := store.Open(path)
	require.NoError(t, err)
	require.True(t, again.Get().StartAtLoginInitialized)
}

func TestEnsureStartAtLoginDefaultPreservesExistingInstallPreference(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)

	called := false
	require.NoError(t, ensureStartAtLoginDefault(st, false,
		func() (string, error) { return "/opt/sidekick", nil },
		func(bool, string) error {
			called = true
			return nil
		},
	))
	require.False(t, called)
	require.True(t, st.Get().StartAtLoginInitialized)
}

func TestEnsureStartAtLoginDefaultRetriesAfterFailure(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)
	executable := func() (string, error) { return "/opt/sidekick", nil }

	require.Error(t, ensureStartAtLoginDefault(st, true, executable, func(bool, string) error {
		return errors.New("autostart unavailable")
	}))
	require.False(t, st.Get().StartAtLoginInitialized)

	require.NoError(t, ensureStartAtLoginDefault(st, true, executable, func(bool, string) error { return nil }))
	require.True(t, st.Get().StartAtLoginInitialized)
}

func TestStateDebugSequence(t *testing.T) {
	t.Parallel()
	require.Equal(t, 3*time.Second, stateDebugInterval)
	require.Equal(t, []engine.Status{
		{State: engine.StateIdle, Detail: "Gray: Waiting for WoW"},
		{State: engine.StateNoLog, Detail: "Red: Combat logging not detected"},
		{State: engine.StateWaiting, Detail: "Orange: Combat logging started, waiting for data"},
		{State: engine.StateRecording, Detail: "Green: Combat log receiving data"},
		{State: engine.StateFinalizing, Detail: "Purple: Finalizing combat log"},
		{State: engine.StateUploading, Detail: "Blue: Uploading or retrying"},
		{State: engine.StateReconnect, Detail: "Yellow: Chronicle sign-in required"},
	}, stateDebugStatuses)
}

func TestEnsureInstallationPersistsStableID(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "state.json")
	st, err := store.Open(path)
	require.NoError(t, err)

	first, err := ensureInstallation(st)
	require.NoError(t, err)
	second, err := ensureInstallation(st)
	require.NoError(t, err)
	require.Equal(t, first.ID, second.ID)
	_, err = uuid.Parse(first.ID)
	require.NoError(t, err)

	again, err := store.Open(path)
	require.NoError(t, err)
	third, err := ensureInstallation(again)
	require.NoError(t, err)
	require.Equal(t, first.ID, third.ID)
}

func TestInstallationMetadataFitsAPI(t *testing.T) {
	t.Parallel()
	require.Equal(t, "short", installationMetadata("short"))
	require.Len(t, installationMetadata(string(make([]byte, 101))), 100)
}

func TestSidekickStatusIncludesWoWDirectories(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("games", "warmane")
	id := sidekick.DirectoryID(dir)
	issues := []sidekick.Issue{{Code: "upload_failed", Message: "A combat log upload failed."}}
	status := sidekickStatus([]wowdir.Install{{
		Flavor: "Warmane", Dir: dir,
		BaseURL: "https://warmane.chronicleclassic.com", Realmlist: "logon.warmane.com",
		DetectedLogFormat: logformat.LogFormat335aCcAddon,
	}}, nil, issues, "windows/amd64", "1.2.3", true)
	require.Equal(t, sidekick.Status{
		Platform: "windows/amd64", SidekickVersion: "1.2.3",
		StartAtLogin: true, AutoUploadCapabilities: sidekick.AutoUploadCapabilities(),
		WoWDirectories: []sidekick.WoWDirectory{{
			ID: id, Path: dir, TenantName: "Warmane",
			TenantBaseURL: "https://warmane.chronicleclassic.com", Realmlist: "logon.warmane.com",
			LogFormat: logformat.LogFormat335aCcAddon,
			Inspection: inspection.Report{
				Status: inspection.StatusActionRequired,
				Checks: []inspection.Check{{
					ID: "addon.chronicle_companion_wotlk", Category: inspection.CategoryAddon,
					Name: "ChronicleCompanionWoTLK", Required: true, Status: inspection.CheckMissing,
				}},
			},
		}},
		Issues: issues,
	}, status)
}

func TestSidekickStatusIncludesInspection(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "Interface", "AddOns", "ChronicleCompanionTBC"), 0o755))
	status := sidekickStatus([]wowdir.Install{{
		Flavor: "Moonwell", Dir: dir, BaseURL: "https://moonwell.chronicleclassic.com",
		DetectedLogFormat: logformat.LogFormat243CcAddon,
	}}, nil, nil, "windows/amd64", "1.2.3", false)

	require.Equal(t, inspection.Report{
		Status: inspection.StatusReady,
		Checks: []inspection.Check{{
			ID: "addon.chronicle_companion_tbc", Category: inspection.CategoryAddon,
			Name: "ChronicleCompanionTBC", Required: true, Status: inspection.CheckPresent,
		}},
	}, status.WoWDirectories[0].Inspection)
}

func TestSidekickStatusUsesEmptyRequiredCollections(t *testing.T) {
	t.Parallel()

	status := sidekickStatus(nil, nil, nil, "windows/amd64", "1.2.3", false)
	require.NotNil(t, status.AutoUploadCapabilities)
	require.NotNil(t, status.WoWDirectories)
	require.NotNil(t, status.Issues)

	body, err := json.Marshal(status)
	require.NoError(t, err)
	require.Contains(t, string(body), `"wow_directories":[]`)
	require.Contains(t, string(body), `"issues":[]`)
}

func TestSidekickStatusUsesLocalOverrideBeforeDetectedFormat(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("games", "classic-era")
	install := wowdir.Install{
		Flavor: "_classic_era_", Dir: dir, BaseURL: tenant.ForeverBaseURL,
		DetectedLogFormat: logformat.LogFormatHermesproxy1142Cc,
	}

	status := sidekickStatus([]wowdir.Install{install}, nil, nil, "windows/amd64", "1.2.3", false)
	require.Equal(t, logformat.LogFormatHermesproxy1142Cc, status.WoWDirectories[0].LogFormat)

	overrides := map[string]logformat.LogFormat{sidekick.DirectoryID(dir): logformat.LogFormat243CcAddon}
	status = sidekickStatus([]wowdir.Install{install}, overrides, nil, "windows/amd64", "1.2.3", false)
	require.Equal(t, logformat.LogFormat243CcAddon, status.WoWDirectories[0].LogFormat)
}

func TestSidekickStatusLimitsWoWDirectories(t *testing.T) {
	t.Parallel()
	installs := make([]wowdir.Install, maxStatusWoWDirectories+1)
	for i := range installs {
		installs[i] = wowdir.Install{Flavor: "WoW", Dir: filepath.Join("games", string(rune('a'+i))), BaseURL: "https://example.com"}
	}
	require.Len(t, sidekickStatus(installs, nil, nil, "linux/amd64", "dev", false).WoWDirectories, maxStatusWoWDirectories)
}

func TestAutoUploadTriggerUsesDirectoryConfig(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := fakeLegacyInstall(t, root, "Warmane", "logon.warmane.com")
	st, err := store.Open(filepath.Join(root, "state.json"))
	require.NoError(t, err)
	require.NoError(t, st.Update(func(s *store.State) {
		s.AutoUploadOn = true
		s.WoWPaths = []string{dir}
		s.WoWPathsSet = true
		s.WoWLogFormats = map[string]logformat.LogFormat{
			sidekick.DirectoryID(dir): logformat.LogFormat335aCcAddon,
		}
		s.Config = sidekick.SidekickConfig{
			Version: sidekick.CurrentConfigVersion,
			Archive: sidekick.ArchivePolicy{Enabled: true, RetentionDays: 7},
			WoWDirectories: map[string]sidekick.WoWDirectoryConfig{
				sidekick.DirectoryID(dir): {AutoUpload: sidekick.AutoUploadOnGameExit},
			},
		}
	}))
	a := &app{store: st, layout: tenant.DefaultLayout}
	install := wowdir.Install{Dir: dir}
	require.True(t, a.autoUploadTrigger(install).OnExit)
	require.True(t, a.captureSidekickStorage(install))
	require.False(t, a.autoUploadTrigger(wowdir.Install{Dir: filepath.Join(dir, "other")}).OnExit)
	require.Equal(t, logformat.LogFormat335aCcAddon, a.logFormatForPath(filepath.Join(dir, "Logs", "WoWCombatLog.txt")))
}

func TestAutoUploadTriggerDefaultsToOnGameExit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := fakeLegacyInstall(t, root, "Capy", "apac.capycraft.io")
	st, err := store.Open(filepath.Join(root, "state.json"))
	require.NoError(t, err)
	directoryID := sidekick.DirectoryID(dir)
	require.NoError(t, st.Update(func(s *store.State) {
		s.AutoUploadOn = true
		s.WoWPaths = []string{dir}
		s.WoWPathsSet = true
		s.WoWLogFormats = map[string]logformat.LogFormat{directoryID: logformat.LogFormat112aCcAddon}
		s.Config = sidekick.DefaultConfig()
	}))
	a := &app{store: st, layout: tenant.DefaultLayout}

	require.True(t, a.autoUploadTrigger(wowdir.Install{Dir: dir}).OnExit)
}

func TestAutoUploadTriggerHonorsExplicitDisabledConfig(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := fakeLegacyInstall(t, root, "Capy", "apac.capycraft.io")
	st, err := store.Open(filepath.Join(root, "state.json"))
	require.NoError(t, err)
	directoryID := sidekick.DirectoryID(dir)
	require.NoError(t, st.Update(func(s *store.State) {
		s.AutoUploadOn = true
		s.WoWLogFormats = map[string]logformat.LogFormat{directoryID: logformat.LogFormat112aCcAddon}
		s.Config = sidekick.DefaultConfig()
		s.Config.WoWDirectories[directoryID] = sidekick.WoWDirectoryConfig{AutoUpload: sidekick.AutoUploadDisabled}
	}))
	a := &app{store: st, layout: tenant.DefaultLayout}

	require.False(t, a.autoUploadTrigger(wowdir.Install{Dir: dir}).OnExit)
}

func TestTBCConfigEnablesExitUploadWithoutSidekickStorage(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := fakeLegacyInstall(t, root, "Moonwell", "login.moonwell.su")
	st, err := store.Open(filepath.Join(root, "state.json"))
	require.NoError(t, err)
	directoryID := sidekick.DirectoryID(dir)
	require.NoError(t, st.Update(func(s *store.State) {
		s.AutoUploadOn = true
		s.WoWPaths = []string{dir}
		s.WoWPathsSet = true
		s.WoWLogFormats = map[string]logformat.LogFormat{directoryID: logformat.LogFormat243CcAddon}
		s.Config = sidekick.SidekickConfig{
			Version: sidekick.CurrentConfigVersion,
			Archive: sidekick.ArchivePolicy{Enabled: true, RetentionDays: 7},
			WoWDirectories: map[string]sidekick.WoWDirectoryConfig{
				directoryID: {AutoUpload: sidekick.AutoUploadOnGameExit},
			},
		}
	}))
	a := &app{store: st, layout: tenant.DefaultLayout}
	install := wowdir.Install{Dir: dir}

	require.True(t, a.autoUploadTrigger(install).OnExit)
	require.False(t, a.captureSidekickStorage(install))
	require.Equal(t, logformat.LogFormat243CcAddon, a.logFormatForPath(filepath.Join(dir, "Logs", "WoWCombatLog.txt")))
}

func TestViewSettingsRefreshesStatusAndConfigBeforeOpening(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)
	require.NoError(t, st.Update(func(s *store.State) { s.UploadTarget = ui.TargetChronicle }))

	config := sidekick.DefaultConfig()
	config.Archive.RetentionDays = 30
	configHash, err := sidekick.HashConfig(config)
	require.NoError(t, err)

	statusCh := make(chan sidekick.Status, 1)
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/api/v1/sidekick/status" {
			http.NotFound(w, r)
			return
		}
		var status sidekick.Status
		if err := json.NewDecoder(r.Body).Decode(&status); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		statusCh <- status
		_ = json.NewEncoder(w).Encode(sidekick.UpdateResponse{
			SettingsURL: server.URL + "/settings/sidekick",
			ConfigHash:  configHash,
			Config:      &config,
		})
	}))
	t.Cleanup(server.Close)

	dataDir := t.TempDir()
	a := &app{
		server:  server.URL,
		dataDir: dataDir,
		store:   st,
		logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		token: &oauth2.Token{
			AccessToken: "access-token",
			Expiry:      time.Now().Add(time.Hour),
		},
		installation: installationInfo{Platform: "windows/amd64", Version: "test"},
	}
	var opened string
	a.viewSettings(context.Background(), func(u string) { opened = u })

	require.Equal(t, server.URL+"/settings/sidekick", opened)
	require.Equal(t, configHash, st.Get().EffectiveConfigHash())
	require.Equal(t, 30, st.Get().EffectiveConfig().Archive.RetentionDays)
	status := <-statusCh
	snapshot, err := os.ReadFile(filepath.Join(dataDir, lastHeartbeatFile))
	require.NoError(t, err)
	var saved sidekick.Status
	require.NoError(t, json.Unmarshal(snapshot, &saved))
	require.Equal(t, status, saved)
	require.Equal(t, "windows/amd64", status.Platform)
	require.Equal(t, "test", status.SidekickVersion)
}

func TestResolveSettingsURL(t *testing.T) {
	t.Parallel()
	const base = "https://chronicle.example"
	require.Equal(t, "https://chronicle.example/settings/sidekick", resolveSettingsURL(base, "/settings/sidekick"))
	require.Equal(t, "https://chronicle.example/settings/sidekick", resolveSettingsURL(base, "https://chronicle.example/settings/sidekick"))
	require.Empty(t, resolveSettingsURL(base, "https://evil.example/settings"))
	require.Empty(t, resolveSettingsURL(base, "javascript:alert(1)"))
}

func TestReconcileConfigPersistsMismatch(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "state.json")
	st, err := store.Open(path)
	require.NoError(t, err)
	directoryID := sidekick.DirectoryID("/wow/warmane")
	cfg := sidekick.SidekickConfig{
		Version: sidekick.CurrentConfigVersion,
		Archive: sidekick.ArchivePolicy{Enabled: true, RetentionDays: 7},
		WoWDirectories: map[string]sidekick.WoWDirectoryConfig{
			directoryID: {AutoUpload: sidekick.AutoUploadOnGameExit},
		},
	}

	hash, err := sidekick.HashConfig(cfg)
	require.NoError(t, err)
	changed, err := reconcileConfig(st, sidekick.UpdateResponse{ConfigHash: hash, Config: &cfg})
	require.NoError(t, err)
	require.True(t, changed)

	again, err := store.Open(path)
	require.NoError(t, err)
	require.Equal(t, hash, again.Get().EffectiveConfigHash())
	require.Equal(t, sidekick.AutoUploadOnGameExit, again.Get().EffectiveConfig().WoWDirectories[directoryID].AutoUpload)
}

func TestReconcileConfigToleratesAbsentConfig(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)

	changed, err := reconcileConfig(st, sidekick.UpdateResponse{ConfigHash: "desired"})
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, "03ba74a583c3e096527eb448a456583b975a0f8c32d8517c630ff3954e3528e4", st.Get().EffectiveConfigHash())
}

func TestReconcileConfigRejectsUnknownVersion(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)
	cfg := sidekick.SidekickConfig{Version: sidekick.CurrentConfigVersion + 1}

	changed, err := reconcileConfig(st, sidekick.UpdateResponse{ConfigHash: "future", Config: &cfg})
	require.ErrorContains(t, err, "unsupported Sidekick config version")
	require.False(t, changed)
	require.Equal(t, "03ba74a583c3e096527eb448a456583b975a0f8c32d8517c630ff3954e3528e4", st.Get().EffectiveConfigHash())
}

func TestReconcileConfigRejectsMismatchedHash(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)
	directoryID := sidekick.DirectoryID("/wow/warmane")
	cfg := sidekick.SidekickConfig{
		Version: sidekick.CurrentConfigVersion,
		Archive: sidekick.ArchivePolicy{Enabled: true, RetentionDays: 7},
		WoWDirectories: map[string]sidekick.WoWDirectoryConfig{
			directoryID: {AutoUpload: sidekick.AutoUploadOnGameExit},
		},
	}

	changed, err := reconcileConfig(st, sidekick.UpdateResponse{ConfigHash: "wrong", Config: &cfg})
	require.ErrorContains(t, err, "config hash mismatch")
	require.False(t, changed)
	require.Empty(t, st.Get().EffectiveConfig().WoWDirectories)
	require.Equal(t, "03ba74a583c3e096527eb448a456583b975a0f8c32d8517c630ff3954e3528e4", st.Get().EffectiveConfigHash())
}

func TestWoWFolderErrorIsActionable(t *testing.T) {
	t.Parallel()
	title, message := wowFolderError(&wowdir.UnsupportedRealmError{Host: "logon.example.test"})
	require.Equal(t, "Unsupported WoW server", title)
	require.Contains(t, message, "logon.example.test")
	require.Contains(t, message, "not added")

	title, message = wowFolderError(errors.New("bad folder"))
	require.Equal(t, "WoW folder not recognized", title)
	require.Contains(t, message, "not added")
}

func TestCancelPairingCancelsActiveContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	a := &app{pairing: true, pairCancel: cancel}

	a.cancelPairing()

	require.ErrorIs(t, ctx.Err(), context.Canceled)
}

func TestBeginPairingCommitSerializesCancellation(t *testing.T) {
	t.Parallel()

	canceledCtx, cancel := context.WithCancel(context.Background())
	canceled := &app{pairing: true, pairCancel: cancel}
	canceled.cancelPairing()
	require.False(t, canceled.beginPairingCommit(canceledCtx))

	approvedCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	approved := &app{pairing: true, pairCancel: cancel}
	require.True(t, approved.beginPairingCommit(approvedCtx))
	approved.cancelPairing()
	require.NoError(t, approvedCtx.Err())
}

func TestPairingStatusShowsDeviceCode(t *testing.T) {
	t.Parallel()
	require.Equal(t, "Waiting for device code…", pairingStatus(i18n.English, ""))
	require.Equal(t, "Code ABCD-EFGH: approve in your browser…", pairingStatus(i18n.English, "ABCD-EFGH"))
	require.Equal(t, "Код ABCD-EFGH: подтвердите в браузере…", pairingStatus(i18n.Russian, "ABCD-EFGH"))
}

func TestAddAndRemoveWoWPaths(t *testing.T) {
	t.Parallel()
	st := store.State{WoWPath: filepath.Join("old", "wow")}
	require.True(t, addWoWPath(&st, filepath.Join("new", "wow")))
	require.True(t, st.WoWPathsSet)
	require.Empty(t, st.WoWPath)
	require.Equal(t, []string{filepath.Join("old", "wow"), filepath.Join("new", "wow")}, st.WoWPaths)
	require.False(t, addWoWPath(&st, filepath.Join("new", "wow")))

	removeWoWPath(&st, filepath.Join("old", "wow"))
	require.Equal(t, []string{filepath.Join("new", "wow")}, st.WoWPaths)
	removeWoWPath(&st, filepath.Join("new", "wow"))
	require.Empty(t, st.WoWPaths)
}

func TestRememberDetectedLogFormatsPreservesUserSelection(t *testing.T) {
	t.Parallel()
	first := filepath.Join("games", "one")
	second := filepath.Join("games", "two")
	firstID := sidekick.DirectoryID(first)
	secondID := sidekick.DirectoryID(second)
	st := store.State{WoWLogFormats: map[string]logformat.LogFormat{
		firstID: logformat.LogFormat335aCcAddon,
	}}

	rememberDetectedLogFormats(&st, []wowdir.Install{
		{Dir: first, DetectedLogFormat: logformat.LogFormat112aCcAddon},
		{Dir: second, DetectedLogFormat: logformat.LogFormat243CcAddon},
	})

	require.Equal(t, logformat.LogFormat335aCcAddon, st.WoWLogFormats[firstID])
	require.Equal(t, logformat.LogFormat243CcAddon, st.WoWLogFormats[secondID])
}

func TestAddDetectedWoWPathsPreservesManualFolders(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	manual := fakeLegacyInstall(t, root, "Manual", "apac.capycraft.io")
	detected := fakeLegacyInstall(t, root, "Detected", "logon.warmane.com")
	st := store.State{WoWPaths: []string{manual}}

	added := addDetectedWoWPaths(&st, []wowdir.Install{
		{Dir: manual},
		{Dir: detected},
		{Dir: detected},
	}, tenant.DefaultLayout)

	require.Equal(t, []string{detected}, added)
	require.True(t, st.WoWPathsSet)
	require.Equal(t, []string{manual, detected}, st.WoWPaths)
	require.Empty(t, st.WoWPath)
	require.Empty(t, addDetectedWoWPaths(&st, []wowdir.Install{{Dir: detected}}, tenant.DefaultLayout))
}

func TestAutomaticWoWFallbackStopsAfterFolderListIsManaged(t *testing.T) {
	t.Parallel()
	require.True(t, useAutomaticWoWFallback(store.State{}))
	require.False(t, useAutomaticWoWFallback(store.State{WoWPaths: []string{"/wow"}}))
	require.False(t, useAutomaticWoWFallback(store.State{WoWPathsSet: true}))
	require.False(t, useAutomaticWoWFallback(store.State{WoWPath: "/legacy/wow"}))
}

func TestAddDetectedWoWPathsDeduplicatesSymlink(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	manual := fakeLegacyInstall(t, root, "Manual", "apac.capycraft.io")
	alias := filepath.Join(root, "Manual alias")
	if err := os.Symlink(manual, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	st := store.State{WoWPaths: []string{manual}}
	require.Empty(t, addDetectedWoWPaths(&st, []wowdir.Install{{Dir: alias}}, tenant.DefaultLayout))
	require.Equal(t, []string{manual}, st.WoWPaths)
}

func TestSetLogFormatPersistsLocalSelection(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)
	a := &app{store: st}
	install := wowdir.Install{Dir: filepath.Join("games", "wow")}

	require.NoError(t, a.setLogFormat(install, logformat.LogFormat243CcAddon))
	require.Equal(t, logformat.LogFormat243CcAddon, st.Get().WoWLogFormats[sidekick.DirectoryID(install.Dir)])
	require.NoError(t, a.setLogFormat(install, logformat.LogFormatV22Cleu))
	require.Equal(t, logformat.LogFormatV22Cleu, st.Get().WoWLogFormats[sidekick.DirectoryID(install.Dir)])
	require.Error(t, a.setLogFormat(install, logformat.LogFormatV9Cleu))
}

func TestInstallsReturnsAllConfiguredWoWFolders(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	capy := fakeLegacyInstall(t, root, "Capy", "apac.capycraft.io")
	warmane := fakeLegacyInstall(t, root, "Warmane", "logon.warmane.com")

	st, err := store.Open(filepath.Join(root, "state.json"))
	require.NoError(t, err)
	require.NoError(t, st.Update(func(s *store.State) {
		s.WoWPaths = []string{capy, warmane, capy}
		s.UploadTarget = ui.TargetChronicle
	}))

	a := &app{store: st, layout: tenant.DefaultLayout}
	got := a.installs()
	require.Len(t, got, 2)
	require.Equal(t, capy, got[0].Dir)
	require.Equal(t, "https://capy.chronicleclassic.com", got[0].BaseURL)
	require.Equal(t, warmane, got[1].Dir)
	require.Equal(t, "https://warmane.chronicleclassic.com", got[1].BaseURL)
}

func TestInstallsSelectsLogsForLocalLogFormat(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	vanilla := fakeLegacyInstall(t, root, "Vanilla", "apac.capycraft.io")
	tbc := fakeLegacyInstall(t, root, "TBC", "login.moonwell.su")
	st, err := store.Open(filepath.Join(root, "state.json"))
	require.NoError(t, err)
	require.NoError(t, st.Update(func(s *store.State) {
		s.WoWPaths = []string{vanilla, tbc}
		s.WoWPathsSet = true
		s.WoWLogFormats = map[string]logformat.LogFormat{
			sidekick.DirectoryID(vanilla): logformat.LogFormat112aCcAddon,
			sidekick.DirectoryID(tbc):     logformat.LogFormat243CcAddon,
		}
	}))

	a := &app{store: st, layout: tenant.DefaultLayout}
	got := a.installs()
	require.Len(t, got, 2)
	require.Equal(t, wowdir.ChronicleCustomLogGlobs(vanilla), got[0].LogGlobs)
	require.Equal(t, wowdir.WoWCombatLogGlobs(tbc), got[1].LogGlobs)
	require.Equal(t, "_thrall.txt", a.appendGroupKey(got[0], filepath.Join(vanilla, "CustomData", "Chronicle_Thrall.txt")))
	require.Empty(t, a.appendGroupKey(got[1], filepath.Join(tbc, "Logs", "WoWCombatLog.txt")))
	require.True(t, a.companionRPCEnabled(got[0]))
	require.False(t, a.companionRPCEnabled(got[1]))
}

func TestInstallsRereadsChangedRealmlist(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := fakeLegacyInstall(t, root, "Swappable", "apac.capycraft.io")
	st, err := store.Open(filepath.Join(root, "state.json"))
	require.NoError(t, err)
	require.NoError(t, st.Update(func(s *store.State) {
		s.WoWPaths = []string{dir}
		s.WoWPathsSet = true
		s.UploadTarget = ui.TargetChronicle
	}))
	a := &app{store: st, layout: tenant.DefaultLayout}

	require.Equal(t, "https://capy.chronicleclassic.com", a.installs()[0].BaseURL)
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, "realmlist.wtf"),
		[]byte("set realmlist logon.warmane.com\n"),
		0o644,
	))
	require.Equal(t, "https://warmane.chronicleclassic.com", a.installs()[0].BaseURL)
}

func TestInstallsDeduplicatesConfiguredPathAliases(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	manual := fakeLegacyInstall(t, root, "Manual", "apac.capycraft.io")
	alias := filepath.Join(root, "Manual alias")
	if err := os.Symlink(manual, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	st, err := store.Open(filepath.Join(root, "state.json"))
	require.NoError(t, err)
	require.NoError(t, st.Update(func(s *store.State) {
		s.WoWPaths = []string{manual, alias}
		s.WoWPathsSet = true
	}))

	a := &app{store: st, layout: tenant.DefaultLayout}
	got := a.installs()
	require.Len(t, got, 1)
	require.Equal(t, manual, got[0].Dir)
}

func TestInstallsReadsLegacySingleWoWPath(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	octo := fakeLegacyInstall(t, root, "Octo", "play.octowow.st")
	st, err := store.Open(filepath.Join(root, "state.json"))
	require.NoError(t, err)
	require.NoError(t, st.Update(func(s *store.State) { s.WoWPath = octo }))

	a := &app{store: st, layout: tenant.DefaultLayout}
	got := a.installs()
	require.Len(t, got, 1)
	require.Equal(t, octo, got[0].Dir)
}

func TestCaptureForeverScoutingUsesOnlyV22Format(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	st, err := store.Open(filepath.Join(root, "state.json"))
	require.NoError(t, err)
	install := wowdir.Install{Dir: filepath.Join(root, "wow")}
	require.NoError(t, st.Update(func(s *store.State) {
		s.UploadTarget = ui.TargetChronicle
		s.WoWLogFormats = map[string]logformat.LogFormat{
			sidekick.DirectoryID(install.Dir): logformat.LogFormatV22Cleu,
		}
	}))
	a := &app{store: st}
	require.True(t, a.captureForeverScouting(install))
	require.False(t, a.captureSidekickStorage(install))

	require.NoError(t, st.Update(func(s *store.State) {
		s.WoWLogFormats[sidekick.DirectoryID(install.Dir)] = logformat.LogFormat335aCcAddon
	}))
	require.False(t, a.captureForeverScouting(install))
	require.True(t, a.captureSidekickStorage(install))
}

func fakeLegacyInstall(t *testing.T, root, name, realmlist string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "Logs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "realmlist.wtf"), []byte("set realmlist "+realmlist+"\n"), 0o644))
	return dir
}

func TestForeverFormatIntegration(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".flavor.info"), []byte("Product Flavor!STRING:0\nwowf\n"), 0o644))
	installs, err := wowdir.Resolve(dir, tenant.DefaultLayout)
	require.NoError(t, err)
	st := store.State{}
	rememberDetectedLogFormats(&st, installs)
	require.Equal(t, logformat.LogFormatV22Cleu, st.WoWLogFormats[sidekick.DirectoryID(dir)])
	status := sidekickStatus(installs, st.WoWLogFormats, nil, "windows/amd64", "test", false)
	require.Equal(t, tenant.ForeverBaseURL, status.WoWDirectories[0].TenantBaseURL)
	require.Equal(t, logformat.LogFormatV22Cleu, status.WoWDirectories[0].LogFormat)
	require.Equal(t, inspection.StatusReady, status.WoWDirectories[0].Inspection.Status)
	require.Contains(t, status.AutoUploadCapabilities[logformat.LogFormatV22Cleu], sidekick.AutoUploadOnGameExit)
	require.False(t, logformat.LogFormatV22Cleu.IncludesSidekickStorage())
}

func TestRemoveWoWFolderRemovesTheConfiguredFolderItCameFrom(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)
	root := t.TempDir()
	capy := fakeLegacyInstall(t, root, "Capy", "apac.capycraft.io")
	warmane := fakeLegacyInstall(t, t.TempDir(), "Warmane", "logon.warmane.com")
	require.NoError(t, st.Update(func(s *store.State) {
		s.WoWPaths = []string{root, warmane}
		s.WoWPathsSet = true
		s.WoWLogFormats = map[string]logformat.LogFormat{sidekick.DirectoryID(capy): logformat.LogFormat335aCcAddon}
	}))
	a := &app{store: st, layout: tenant.DefaultLayout, logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ctx: context.Background()}

	// The window lists the client found inside root; removing it forgets root.
	a.removeWoWFolder(capy)
	require.Equal(t, []string{warmane}, st.Get().WoWPaths)
	require.NotContains(t, st.Get().WoWLogFormats, sidekick.DirectoryID(capy))

	a.removeWoWFolder(warmane)
	require.Empty(t, st.Get().WoWPaths)
	require.True(t, st.Get().WoWPathsSet, "an emptied list stays managed, so detection does not bring it back")
}

func TestAutomaticUploadsAreOffUntilSwitchedOn(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".flavor.info"), []byte("Product Flavor!STRING:0\nwowf\n"), 0o644))
	a := &app{store: st, layout: tenant.DefaultLayout, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	install := wowdir.Install{Dir: dir, DetectedLogFormat: logformat.LogFormatV22Cleu}
	require.NoError(t, st.Update(func(s *store.State) { s.WarcraftLogsMode = string(wcl.ModeLive) }))
	uploads := func(want bool) {
		t.Helper()
		require.Equal(t, want, a.autoUploadTrigger(install).OnExit)
		require.Equal(t, want, liveUploadOn(st.Get()), "the live report is an automatic upload too")
		require.Equal(t, want, warcraftLogsMode(st.Get()) == wcl.ModeLive, "and so is Archon's")
		require.False(t, st.Get().WarcraftLogsOn, "Warcraft Logs has a switch of its own")
	}
	uploads(false)
	a.SetAutoUpload(true)
	uploads(true)
	a.SetAutoUpload(false)
	uploads(false)
	require.True(t, st.Get().AutoUploadOff)
}

func TestAutoUploadOptIn(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		newState, off, signedIn, want bool
	}{
		"a new install":                          {newState: true, signedIn: true},
		"0.40.0 without a sign-in":               {},
		"0.40.0 with one: it has been uploading": {signedIn: true, want: true},
		"0.40.0 with uploads switched off":       {off: true, signedIn: true},
	} {
		st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
		require.NoError(t, err)
		require.NoError(t, st.Update(func(s *store.State) { s.AutoUploadOff = c.off }))
		if !c.newState && !c.off { // a sign-in that cannot be read is asked for again at the next start
			require.Error(t, ensureAutoUploadOptIn(st, false, func() (bool, error) { return false, errors.New("keychain") }), name)
			require.False(t, st.Get().AutoUploadOptIn, name)
		}
		signedIn := func() (bool, error) { return c.signedIn, nil }
		require.NoError(t, ensureAutoUploadOptIn(st, c.newState, signedIn), name)
		require.Equal(t, c.want, st.Get().AutoUploadOn, name)
		require.Equal(t, c.off, st.Get().AutoUploadOff, name)

		// Once only: a later sign-in switches nothing on.
		require.NoError(t, ensureAutoUploadOptIn(st, false, func() (bool, error) { return true, nil }), name)
		require.Equal(t, c.want, st.Get().AutoUploadOn, name)
	}
}

// The sites as the window shows them: off on a new install, and on only with both the switch and the sign-in.
func TestSitesAreOffByDefault(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)
	a := &app{store: st, layout: tenant.DefaultLayout}
	ch := ui.Chronicle{Target: ui.TargetForeverLogs, Site: "foreverlogs.gg"}
	main := func() ui.Site { return a.mainSite(i18n.English, st.Get(), engine.Status{}, ch) }

	require.Equal(t, ui.SiteOff, main().State)
	require.False(t, main().On)
	require.Equal(t, ui.SiteOff, a.warcraftLogsSite(i18n.English, st.Get()).State)

	ch.Connected = true // signed in, not switched on
	require.Equal(t, ui.SiteOff, main().State)
	require.Empty(t, main().Modes)
	require.Contains(t, main().Detail, "Automatic upload is off")

	require.NoError(t, st.Update(func(s *store.State) { s.AutoUploadOn = true }))
	require.Equal(t, ui.SiteReady, main().State)
	require.Len(t, main().Modes, 2)
	ch.Connected = false // switched on, not signed in
	require.Equal(t, ui.SiteSignIn, main().State)
}

func TestBuildStateShowsFoldersLogsAndSettings(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".flavor.info"), []byte("Product Flavor!STRING:0\nwowf\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "Logs"), 0o755))
	older := filepath.Join(dir, "Logs", "WoWCombatLog-010126_100000.txt")
	newer := filepath.Join(dir, "Logs", "WoWCombatLog-020126_100000.txt")
	require.NoError(t, os.WriteFile(older, []byte("old"), 0o644))
	require.NoError(t, os.WriteFile(newer, []byte("newer log"), 0o644))
	require.NoError(t, os.Chtimes(older, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour)))
	require.NoError(t, st.Update(func(s *store.State) {
		s.WoWPaths = []string{dir}
		s.WoWPathsSet = true
		s.Uploaded = map[string]int64{newer: 4}
		s.Language = "ru"
		s.AutoUploadOff = true
		s.CRFeaturesOff = []string{crloot.FeatureBank}
		s.UploadTarget = ui.TargetChronicle
	}))
	// The sign-in server is legacy; the Forever folder uploads to its own site, which the Chronicle card names.
	a := &app{store: st, layout: tenant.DefaultLayout, server: "https://legacy.chronicleclassic.com"}
	a.lang.Store(i18n.Russian)
	a.status = engine.Status{State: engine.StateRecording, Detail: "Recording your combat log."}

	s := a.buildState()
	require.Equal(t, i18n.Russian, s.Lang)
	require.Equal(t, ui.EngineRecording, s.Engine.State)
	require.False(t, s.AutoUpload)
	require.True(t, s.UploadDeclined)
	require.False(t, s.Chronicle.Connected)
	require.Equal(t, "forever.chronicleclassic.com", s.Chronicle.Site)
	require.Len(t, s.Folders, 1)
	f := s.Folders[0]
	require.True(t, f.Forever)
	require.Equal(t, "WoW Forever", f.Client)
	require.Equal(t, string(logformat.LogFormatV22Cleu), f.Format)
	require.Len(t, f.Formats, len(logformat.SidekickFormats()))
	require.NotNil(t, f.Log)
	require.Equal(t, newer, f.Log.Name)
	require.EqualValues(t, len("newer log"), f.Log.Size)
	require.EqualValues(t, 4, f.Log.Uploaded)
	require.False(t, f.Addon.Installed)
}

func TestLootFeaturesFollowTheSwitches(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)
	a := &app{store: st, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	require.Equal(t, crloot.AllFeatures(), a.lootFeatures())

	a.SetFeature(crloot.FeatureBank, false)
	a.SetFeature(crloot.FeatureEvents, false)
	a.SetFeature(crloot.FeatureEvents, false)
	a.SetFeature("nonsense", false)
	want := crloot.AllFeatures()
	want.Bank, want.Events = false, false
	require.Equal(t, want, a.lootFeatures())
	require.ElementsMatch(t, []string{crloot.FeatureBank, crloot.FeatureEvents}, st.Get().CRFeaturesOff)

	a.SetFeature(crloot.FeatureBank, true)
	require.Equal(t, []string{crloot.FeatureEvents}, st.Get().CRFeaturesOff)
}

func TestBuildStateUploadsToForeverLogsByDefault(t *testing.T) {
	t.Parallel()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".flavor.info"), []byte("Product Flavor!STRING:0\nwowf\n"), 0o644))
	require.NoError(t, st.Update(func(s *store.State) {
		s.WoWPaths = []string{dir}
		s.WoWPathsSet = true
	}))
	stored := ""
	a := &app{store: st, layout: tenant.DefaultLayout, server: "https://legacy.chronicleclassic.com"}
	a.flogs = &flogs.Session{Client: &flogs.Client{}, Keychain: flogs.Keychain{
		Load:   func() (string, error) { return stored, nil },
		Save:   func(v string) error { stored = v; return nil },
		Delete: func() error { stored = ""; return nil },
	}}
	a.lang.Store(i18n.English)

	s := a.buildState()
	require.Equal(t, ui.TargetForeverLogs, s.Chronicle.Target)
	require.Len(t, s.Chronicle.Targets, 2)
	require.False(t, s.Chronicle.Connected)
	require.Equal(t, "foreverlogs.gg", s.Chronicle.Site)
	require.Equal(t, flogs.BaseURL, a.installs()[0].BaseURL, "every folder uploads to Forever Logs")
	require.Empty(t, a.engineToken())
	require.False(t, a.captureForeverScouting(a.installs()[0]), "Chronicle's collections artifact is not drained for Forever Logs")

	stored = `{"refresh_token":"r","user_id":7,"username":"Danpiel","signed_in_at":"2026-12-06T00:00:00Z"}`
	a.flogs = &flogs.Session{Client: &flogs.Client{}, Keychain: a.flogs.Keychain}
	require.NoError(t, st.Update(func(s *store.State) {
		s.ForeverLogsGuilds = []store.ForeverLogsGuild{{ID: 5, Name: "Chain Reaction"}}
	}))
	s = a.buildState()
	require.True(t, s.Chronicle.Connected)
	require.Equal(t, "Danpiel", s.Chronicle.User)
	require.Equal(t, "5", s.Chronicle.Guild, "the only guild is picked")
	require.Len(t, s.Chronicle.Guilds, 2, "a personal log and the guild")
	require.NotEmpty(t, a.engineToken())

	require.NoError(t, st.Update(func(s *store.State) { s.UploadTarget = ui.TargetChronicle }))
	require.Equal(t, "https://forever.chronicleclassic.com", a.installs()[0].BaseURL)
	require.Empty(t, a.engineToken(), "no Chronicle sign-in")
}
