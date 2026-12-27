// Command cr-sidekick is the tray app of the guild Chain Reaction: it uploads WoW Forever combat logs and carries raid
// loot and guild data between the guild site and the addon.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/Danpiel/cr-sidekick/internal/autostart"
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
	"github.com/Danpiel/cr-sidekick/internal/upload"
	"github.com/Danpiel/cr-sidekick/internal/watch"
	"github.com/Danpiel/cr-sidekick/internal/wowdir"
)

// version is set at release time with -ldflags "-X main.version=...".
var version = "dev"

// maxLogSize is when uploader.log is rotated at.
const maxLogSize = 4 << 20

func main() {
	if err := run(); err != nil {
		if errors.Is(err, errAlreadyRunning) && !hasArg(os.Args[1:], "--background") && !hasArg(os.Args[1:], "--wait-for-instance") {
			if signalInstance(instanceShow) {
				return // the running Sidekick opens its window
			}
			showError(i18n.Sentence(savedLanguage(), "CR Sidekick is already running. Click its tray icon to open it, or quit it before starting it again."))
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	var (
		server          = flag.String("server", envOr("CHRONICLE_URL", ""), "Chronicle server URL; remembered for later launches")
		wowPath         = flag.String("wow-path", "", "WoW folder, flavor folder or executable (replaces saved folders for this launch and later launches)")
		devToken        = flag.String("dev-token", os.Getenv("CHRONICLE_UPLOADER_TOKEN"), "development only: token to store in the keychain instead of pairing (prefer CHRONICLE_UPLOADER_TOKEN; argv is visible to other processes)")
		background      = flag.Bool("background", false, "start in the system tray without showing the startup window")
		waitForInstance = flag.Bool("wait-for-instance", false, "wait for the previous Sidekick process to exit")
		quit            = flag.Bool("quit", false, "ask the running Sidekick to quit, and wait until it has")
		stateDebug      = flag.Bool("state-debug", false, "preview each tray icon state, advancing every 3 seconds")
		lootServer      = flag.String("loot-server", envOr("CR_LOOT_URL", crloot.DefaultServer), "Chain Reaction loot site URL (also CR_LOOT_URL); for this launch only")
	)
	flag.Usage = func() {
		_, _ = fmt.Fprintf(flag.CommandLine.Output(), "Usage of %s:\n", os.Args[0])
		flag.VisitAll(func(f *flag.Flag) {
			if f.Name != "dev-token" && f.Name != "background" && f.Name != "wait-for-instance" { // hidden internal flags
				_, _ = fmt.Fprintf(flag.CommandLine.Output(), "  -%s\n    \t%s\n", f.Name, f.Usage)
			}
		})
	}
	flag.Parse()
	if *quit {
		return quitInstance(quitWait)
	}
	lootBaseURL, err := crloot.NormalizeServer(*lootServer)
	if err != nil {
		return fmt.Errorf("-loot-server: %w", err)
	}

	// Never compete with the game for CPU.
	prioErr := lowerPriority()

	dir, err := store.Dir()
	if err != nil {
		return fmt.Errorf("find config dir: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lockName := "sidekick.lock"
	if *stateDebug {
		lockName = "sidekick-state-debug.lock"
	}
	lock, err := acquireInstanceWithWait(filepath.Join(dir, lockName), *waitForInstance)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	// The settings of a version before 0.39.0 are under its old name. The preview leaves them where they are.
	var moveErr error
	if !*stateDebug {
		if dir, moveErr = store.MigrateDir(); dir == "" {
			return moveErr
		}
	}
	statePath := filepath.Join(dir, "state.json")
	_, stateErr := os.Stat(statePath)
	newState := errors.Is(stateErr, os.ErrNotExist)
	st, err := store.Open(statePath)
	if err != nil {
		return fmt.Errorf("open state: %w", err)
	}
	installation, err := ensureInstallation(st)
	if err != nil {
		return fmt.Errorf("initialize Sidekick installation: %w", err)
	}

	// There is no terminal for a tray app; log to a file.
	var logger *slog.Logger
	if lf, err := openRotating(filepath.Join(dir, "uploader.log"), maxLogSize); err == nil {
		defer func() { _ = lf.Close() }()
		var w io.Writer = lf
		// Also log to the terminal when started from one.
		if fi, err := os.Stderr.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
			w = io.MultiWriter(lf, os.Stderr)
		}
		logger = slog.New(slog.NewTextHandler(w, nil))
	} else {
		logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	var archiveInstalls []string
	if !*stateDebug {
		setupCrashLog(dir, logger)
		if moveErr != nil {
			logger.Warn("move the settings folder to its new name; the next start tries again", "in_use", dir, "err", moveErr)
		}
		if archiveInstalls, err = st.MoveArchives(); err != nil {
			logger.Warn("move the archived logs to the new folder; the next start tries again", "err", err)
		}
		if err := ensureStartAtLoginDefault(st, newState, os.Executable, autostart.Set); err != nil {
			logger.Warn("enable start at login by default", "err", err)
		}
	}

	if *devToken != "" {
		if err := store.SaveAccessToken(*devToken); err != nil {
			return fmt.Errorf("save token to keychain: %w", err)
		}
	}
	if *wowPath != "" {
		if err := st.Update(func(s *store.State) {
			s.WoWPath = ""
			s.WoWPaths = []string{filepath.Clean(*wowPath)}
			s.WoWPathsSet = true
		}); err != nil {
			return err
		}
	}

	tn := tenant.Resolve(st.Get().Tenant, *server)
	if err := st.Update(func(s *store.State) { s.Tenant = tn }); err != nil {
		return err
	}
	if prioErr != nil {
		logger.Warn("could not lower process priority", "err", prioErr)
	}
	logger.Info("chronicle auth server", "base_url", tn.BaseURL)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	token, err := store.LoadToken()
	if err != nil {
		logger.Warn("load OAuth token", "err", err)
	}
	a := &app{
		server: tn.BaseURL, dataDir: dir, layout: tn.Layout, store: st, logger: logger, ctx: ctx, cancel: cancel, token: token,
		installation: installation, background: *background, stateDebug: *stateDebug,
		dirty:     make(chan struct{}, 1),
		addonBusy: map[string]bool{},
		addonErr:  map[string]string{},

		archiveInstalls: archiveInstalls,
	}
	a.flogs = newForeverLogsSession()
	if !*stateDebug {
		if err := ensureAutoUploadOptIn(st, newState, a.signedInForLogs); err != nil {
			logger.Warn("carry the automatic upload over; the next start tries again", "err", err)
		}
	}
	a.lang.Store(languageOf(st.Get().Language))
	a.finder.onDone = a.refreshUI
	if !*stateDebug {
		a.win = ui.NewWindow("CR Sidekick", a.uiState, a)
		a.win.OnError = a.windowFailed
		a.win.OnOpen = func(open bool) {
			if err := priorityForWindow(open); err != nil {
				logger.Warn("could not change process priority", "window open", open, "err", err)
			}
		}
		// What the window shows until the first State is built.
		a.snap = ui.State{Lang: a.language(), Version: version, Searching: true, SetupHidden: true, Guild: ui.Guild{Server: hostOf(lootBaseURL)}}
	}
	if *stateDebug {
		a.status = stateDebugStatuses[0]
	}
	logger.Info("chain reaction loot server", "base_url", lootBaseURL)
	a.siteURL, a.releaseKick = lootBaseURL, make(chan struct{}, 1)
	a.loot = crloot.New(crloot.Config{
		Server: lootBaseURL,
		Keychain: crloot.Keychain{
			Load: store.LoadCRLootCredentials, Save: store.SaveCRLootCredentials, Delete: store.DeleteCRLootCredentials,
		},
		Ledger:     crloot.StoreLedger{Store: st},
		Installs:   a.lootInstallDirs,
		DeviceName: installation.Name,
		Version:    version,
		Features:   a.lootFeatures,
		Notify:     a.lootNotice,
		OnStatus:   a.onLootStatus,
		Logger:     logger,
	})
	if *server != "" {
		a.uploadOverride = tn.BaseURL
	}
	a.wcl = a.newWarcraftLogs(tn.Layout)
	a.live = a.newLive(tn.Layout)
	if !*stateDebug {
		go a.live.Run(ctx)
		go a.wcl.Run(ctx)
	}
	games := map[string]*watch.Game{}
	runningInstall := func(ctx context.Context, install wowdir.Install) bool {
		id := sidekick.DirectoryID(install.Dir)
		game := games[id]
		if game == nil {
			game = watch.NewGameForInstall(tn.Layout, nil)
			games[id] = game
		}
		return game.Running(ctx, []string{install.Dir})
	}
	a.engine = engine.New(engine.Config{
		Store:                  st,
		Installs:               a.installs,
		AutoUpload:             a.autoUploadTrigger,
		CaptureSidekickStorage: a.captureSidekickStorage,
		CaptureForeverScouting: a.captureForeverScouting,
		AppendGroupKey:         a.appendGroupKey,
		CompanionRPC:           a.companionRPCEnabled,
		Token:                  a.engineToken,
		Service:                a.serviceName,
		Upload: func(ctx context.Context, _ string, req engine.UploadRequest) (upload.Result, error) {
			a.offerWarcraftLogs(req)
			if req.BaseURL == flogs.BaseURL {
				return a.uploadForeverLogs(ctx, req)
			}
			token, err := a.accessToken(ctx)
			if err != nil {
				return upload.Result{}, err
			}
			format := a.logFormatForPath(req.Path)
			storagePath := req.SidekickStoragePath
			if !format.IncludesSidekickStorage() {
				storagePath = ""
			}
			foreverScoutingPath := req.ForeverScoutingPath
			if format != logformat.LogFormatV22Cleu {
				foreverScoutingPath = ""
			}
			c := upload.Client{
				BaseURL: req.BaseURL, Token: token, Format: string(format), Fast: req.Fast,
				SidekickStoragePath: storagePath, ForeverScoutingPath: foreverScoutingPath, AppendLogID: req.AppendLogID,
				UploadID: req.UploadID, ChunkSequence: req.ChunkSequence,
			}
			return c.Upload(ctx, req.Path, req.SourceID, req.Size)
		},
		Reprocess: func(ctx context.Context, _ string, baseURL, logID string) error {
			if baseURL == flogs.BaseURL {
				return errors.New("Forever Logs has no reprocessing")
			}
			token, err := a.accessToken(ctx)
			if err != nil {
				return err
			}
			c := upload.Client{BaseURL: baseURL, Token: token}
			return c.Reprocess(ctx, logID)
		},
		Processing: func(ctx context.Context, _ string, baseURL, logID string) (upload.ProcessingResult, error) {
			if baseURL == flogs.BaseURL {
				return upload.ProcessingResult{State: "complete"}, nil
			}
			token, err := a.accessToken(ctx)
			if err != nil {
				return upload.ProcessingResult{}, err
			}
			c := upload.Client{BaseURL: baseURL, Token: token}
			return c.Processing(ctx, logID)
		},
		// Lookup is the pre-flight check for a log this machine's ledger has
		// never seen. A server without the route answers 404, which reads as
		// "has nothing", and the log is uploaded as before.
		Lookup: func(ctx context.Context, _ string, baseURL, sourceID string) (upload.Have, error) {
			if baseURL == flogs.BaseURL {
				return upload.Have{}, nil // the site cannot be asked; the local ledger is all there is
			}
			token, err := a.accessToken(ctx)
			if err != nil {
				return upload.Have{}, err
			}
			c := upload.Client{BaseURL: baseURL, Token: token}
			return c.Have(ctx, sourceID)
		},
		Running:        watch.NewGame(tn.Layout, nil).Running,
		RunningInstall: runningInstall,
		Notify:         a.notify,
		OnStatus:       a.onStatus,
		Version:        version,
		Logger:         logger,
	})
	if !*stateDebug {
		go func() {
			if err := upload.Ping(ctx, nil, tn.BaseURL); err != nil {
				logger.Error("server check failed", "err", err)
			}
		}()
	}
	return a.runTray(ctx)
}

type installationInfo struct {
	ID       string
	Name     string
	Platform string
	Version  string
}

func installationMetadata(value string) string {
	const maxLength = 100
	if len(value) > maxLength {
		return value[:maxLength]
	}
	return value
}

func ensureInstallation(st *store.Store) (installationInfo, error) {
	state := st.Get()
	id, err := uuid.Parse(state.InstallationID)
	if err != nil || id == uuid.Nil {
		id = uuid.New()
		if err := st.Update(func(s *store.State) { s.InstallationID = id.String() }); err != nil {
			return installationInfo{}, err
		}
	}
	name, err := os.Hostname()
	if err != nil || name == "" {
		name = "CR Sidekick"
	}
	return installationInfo{
		ID: id.String(), Name: installationMetadata(name),
		Platform: installationMetadata(runtime.GOOS + "/" + runtime.GOARCH),
		Version:  installationMetadata(version),
	}, nil
}

const maxStatusWoWDirectories = 50

func logFormatForInstall(install wowdir.Install, overrides map[string]logformat.LogFormat) logformat.LogFormat {
	if format := overrides[sidekick.DirectoryID(install.Dir)]; format.ValidSidekick() {
		return format
	}
	return install.DetectedLogFormat
}

func (a *app) logFormatForPath(path string) logformat.LogFormat {
	overrides := a.store.Get().WoWLogFormats
	for _, install := range a.installs() {
		relative, err := filepath.Rel(install.Dir, path)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			continue
		}
		return logFormatForInstall(install, overrides)
	}
	return ""
}

func (a *app) companionRPCEnabled(install wowdir.Install) bool {
	return logFormatForInstall(install, a.store.Get().WoWLogFormats) == logformat.LogFormat112aCcAddon
}

func (a *app) autoUploadTrigger(install wowdir.Install) watch.Trigger {
	state := a.store.Get()
	if !state.AutoUploadOn {
		return watch.Trigger{}
	}
	mode := sidekick.AutoUploadOnGameExit
	if config, ok := state.EffectiveConfig().WoWDirectories[sidekick.DirectoryID(install.Dir)]; ok {
		mode = config.AutoUpload
	}
	if mode != sidekick.AutoUploadOnGameExit {
		return watch.Trigger{}
	}
	format := logFormatForInstall(install, state.WoWLogFormats)
	for _, supported := range sidekick.AutoUploadCapabilities()[format] {
		if supported == mode {
			return watch.Trigger{OnExit: true}
		}
	}
	return watch.Trigger{}
}

func (a *app) captureSidekickStorage(install wowdir.Install) bool {
	return logFormatForInstall(install, a.store.Get().WoWLogFormats).IncludesSidekickStorage()
}

// captureForeverScouting: the collections artifact is Chronicle's; Forever Logs takes the combat log only, and
// draining the addon's collections for it would lose them.
func (a *app) captureForeverScouting(install wowdir.Install) bool {
	st := a.store.Get()
	return uploadTarget(st) == ui.TargetChronicle && logFormatForInstall(install, st.WoWLogFormats) == logformat.LogFormatV22Cleu
}

func (a *app) appendGroupKey(install wowdir.Install, path string) string {
	if logFormatForInstall(install, a.store.Get().WoWLogFormats) != logformat.LogFormat112aCcAddon {
		return ""
	}
	name := filepath.Base(path)
	if underscore := strings.IndexByte(name, '_'); underscore >= 0 {
		return strings.ToLower(name[underscore:])
	}
	return strings.ToLower(name)
}

func sidekickStatus(installs []wowdir.Install, overrides map[string]logformat.LogFormat, issues []sidekick.Issue, platform, appVersion string, startAtLogin bool) sidekick.Status {
	if len(installs) > maxStatusWoWDirectories {
		installs = installs[:maxStatusWoWDirectories]
	}
	directories := make([]sidekick.WoWDirectory, 0, len(installs))
	for _, install := range installs {
		name := install.Flavor
		if name == "" {
			name = install.BaseURL
		}
		id := sidekick.DirectoryID(install.Dir)
		format := logFormatForInstall(install, overrides)
		directories = append(directories, sidekick.WoWDirectory{
			ID: id, Path: install.Dir, TenantName: name, TenantBaseURL: install.BaseURL,
			Realmlist: install.Realmlist, LogFormat: format,
			Inspection: inspection.Inspect(install.Dir, format),
		})
	}
	return sidekick.Status{
		Platform: platform, SidekickVersion: appVersion,
		StartAtLogin: startAtLogin, AutoUploadCapabilities: sidekick.AutoUploadCapabilities(),
		WoWDirectories: directories,
		Issues:         append([]sidekick.Issue{}, issues...),
	}
}

func configuredWoWPaths(st store.State) []string {
	paths := append([]string(nil), st.WoWPaths...)
	if len(paths) == 0 && st.WoWPath != "" {
		paths = []string{st.WoWPath}
	}
	return paths
}

func addWoWPath(st *store.State, path string) bool {
	st.WoWPathsSet = true
	path = filepath.Clean(path)
	paths := configuredWoWPaths(*st)
	for _, existing := range paths {
		if existing == path {
			st.WoWPath = ""
			st.WoWPaths = paths
			return false
		}
	}
	st.WoWPath = ""
	st.WoWPaths = append(paths, path)
	return true
}

func rememberDetectedLogFormats(st *store.State, installs []wowdir.Install) {
	if st.WoWLogFormats == nil {
		st.WoWLogFormats = map[string]logformat.LogFormat{}
	}
	for _, install := range installs {
		id := sidekick.DirectoryID(install.Dir)
		if _, selected := st.WoWLogFormats[id]; selected || !install.DetectedLogFormat.ValidSidekick() {
			continue
		}
		st.WoWLogFormats[id] = install.DetectedLogFormat
	}
}

func canonicalWoWPath(path string) string {
	path = filepath.Clean(path)
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return path
}

func addDetectedWoWPaths(st *store.State, installs []wowdir.Install, layout tenant.Layout) []string {
	seen := map[string]bool{}
	for _, path := range configuredWoWPaths(*st) {
		seen[canonicalWoWPath(path)] = true
		resolved, err := wowdir.Resolve(path, layout)
		if err != nil {
			continue
		}
		for _, install := range resolved {
			seen[canonicalWoWPath(install.Dir)] = true
		}
	}

	var added []string
	for _, install := range installs {
		path := filepath.Clean(install.Dir)
		key := canonicalWoWPath(path)
		if seen[key] {
			continue
		}
		seen[key] = true
		if addWoWPath(st, path) {
			added = append(added, path)
		}
	}
	return added
}

func removeWoWPath(st *store.State, path string) {
	st.WoWPathsSet = true
	path = filepath.Clean(path)
	paths := configuredWoWPaths(*st)
	kept := paths[:0]
	for _, existing := range paths {
		if existing != path {
			kept = append(kept, existing)
		}
	}
	st.WoWPath = ""
	st.WoWPaths = append([]string(nil), kept...)
}

func useAutomaticWoWFallback(st store.State) bool {
	return len(configuredWoWPaths(st)) == 0 && !st.WoWPathsSet
}

// installs returns every configured WoW client. State from releases that only
// supported one folder is treated as a one-element list. Auto-detection is used
// only for fresh and older state whose folder list has never been managed.
func (a *app) installs() []wowdir.Install {
	found, _ := a.installsWithin(-1)
	return found
}

// installsWithin is installs for a caller that cannot wait: ok is false when the first look for WoW on this computer
// takes longer than wait. A negative wait has no limit.
func (a *app) installsWithin(wait time.Duration) (found []wowdir.Install, ok bool) {
	st := a.store.Get()
	paths := configuredWoWPaths(st)

	if useAutomaticWoWFallback(st) {
		found, ok = a.finder.installs(a.detectWoW, wait)
		if !ok {
			return nil, false
		}
	} else {
		seen := map[string]bool{}
		for _, path := range paths {
			installs, err := wowdir.Resolve(path, a.layout)
			if err != nil {
				continue
			}
			for _, install := range installs {
				key := canonicalWoWPath(install.Dir)
				if !seen[key] {
					seen[key] = true
					found = append(found, install)
				}
			}
		}
	}
	forever := uploadTarget(st) == ui.TargetForeverLogs
	for i := range found {
		switch logFormatForInstall(found[i], st.WoWLogFormats) {
		case logformat.LogFormat112aCcAddon:
			found[i].LogGlobs = wowdir.ChronicleCustomLogGlobs(found[i].Dir)
		case logformat.LogFormatHermesproxy1142Cc, logformat.LogFormat243CcAddon, logformat.LogFormat335aCcAddon:
			found[i].LogGlobs = wowdir.WoWCombatLogGlobs(found[i].Dir)
		}
		switch {
		case forever:
			found[i].BaseURL = flogs.BaseURL
		case a.uploadOverride != "":
			found[i].BaseURL = a.uploadOverride
		}
	}
	return found, true
}

func (a *app) detectWoW() []wowdir.Install {
	return wowdir.Detect(wowdir.StandardRoots(), a.layout)
}

// savedLanguage reads the interface language from the state file without opening the store, for messages shown
// before Sidekick starts (another Sidekick may hold the store).
func savedLanguage() string {
	dir, err := store.Dir()
	if err != nil {
		return languageOf("")
	}
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return languageOf("")
	}
	var st struct {
		Language string `json:"language"`
	}
	_ = json.Unmarshal(b, &st)
	return languageOf(st.Language)
}

// languageOf is the interface language: the one chosen, else the system's.
func languageOf(chosen string) string {
	if chosen == "" {
		chosen = systemLanguage()
	}
	return i18n.Normalize(chosen)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
