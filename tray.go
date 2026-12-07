package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/systray"
	"github.com/ncruces/zenity"
	"golang.org/x/oauth2"

	"github.com/Danpiel/cr-sidekick/internal/addon"
	"github.com/Danpiel/cr-sidekick/internal/autostart"
	"github.com/Danpiel/cr-sidekick/internal/crloot"
	"github.com/Danpiel/cr-sidekick/internal/engine"
	"github.com/Danpiel/cr-sidekick/internal/flogs"
	"github.com/Danpiel/cr-sidekick/internal/i18n"
	"github.com/Danpiel/cr-sidekick/internal/logformat"
	"github.com/Danpiel/cr-sidekick/internal/pair"
	"github.com/Danpiel/cr-sidekick/internal/sidekick"
	"github.com/Danpiel/cr-sidekick/internal/store"
	"github.com/Danpiel/cr-sidekick/internal/tenant"
	"github.com/Danpiel/cr-sidekick/internal/ui"
	"github.com/Danpiel/cr-sidekick/internal/update"
	"github.com/Danpiel/cr-sidekick/internal/upload"
	"github.com/Danpiel/cr-sidekick/internal/wowdir"
)

type app struct {
	server         string
	dataDir        string
	uploadOverride string
	layout         tenant.Layout
	store          *store.Store
	logger         *slog.Logger
	engine         *engine.Engine
	ctx            context.Context
	cancel         context.CancelFunc
	installation   installationInfo
	background     bool
	stateDebug     bool

	// win is the settings window; nil in tests.
	win *ui.Window
	// lang is the interface language, an i18n code.
	lang atomic.Value
	// dirty asks refreshLoop to rebuild the window's State.
	dirty chan struct{}
	// snap is the window's State, rebuilt by refreshLoop so a frame never waits on the disk.
	snapMu sync.Mutex
	snap   ui.State

	mu     sync.Mutex
	status engine.Status
	// statusSeen is set by the engine's first status: until then whether the game runs is not known.
	statusSeen bool
	tray       trayItems
	ready      bool

	updateLink    string
	updateVersion string
	settingsURL   string
	updating      bool
	pairing       bool               // a pairing is in flight
	pairCancel    context.CancelFunc // cancels the active pairing request and poll
	pairCode      string             // device code shown while the pairing is waiting
	pairMsg       string             // last pairing outcome, shown until the next attempt
	launching     bool               // a Launch game request is waiting for the game to appear

	// flogs is the sign-in to Forever Logs; flogsPairing is set while its browser sign-in runs.
	flogs        *flogs.Session
	flogsPairing bool
	flogsCancel  context.CancelFunc
	flogsMsg     string // the last sign-in outcome, shown until the next attempt

	authMu      sync.Mutex
	token       *oauth2.Token
	heartbeatMu sync.Mutex
	tokenDirty  bool

	// loot is the guild sync with the Chain Reaction site, separate from Chronicle.
	loot *crloot.Service

	// The guild addon: its newest release, and installs in flight or failed by Forever folder.
	addonMu       sync.Mutex
	addonRelease  addon.Release
	addonChecking bool
	addonBusy     map[string]bool
	addonErr      map[string]string
	// addonAutoMu keeps one automatic update pass at a time.
	addonAutoMu sync.Mutex

	// stopOnce logs why Sidekick quits, once: the first reason given is the real one.
	stopOnce sync.Once
}

// trayItems is the tray menu. Everything else lives in the settings window.
type trayItems struct {
	status, open, launch, upload, report, update, quit *systray.MenuItem
}

// language returns the interface language.
func (a *app) language() string {
	if l, ok := a.lang.Load().(string); ok {
		return l
	}
	return i18n.English
}

// t is i18n.T in the interface language.
func (a *app) t(key string, args ...any) string { return i18n.T(a.language(), key, args...) }

// notify shows a notification, translating the app's English sentences.
func (a *app) notify(title, message string) {
	l := a.language()
	notify(i18n.Sentence(l, title), i18n.Sentence(l, message))
}

func (a *app) runTray(ctx context.Context) error {
	go func() {
		<-ctx.Done()
		a.stop("signal") // logged only when nothing in Sidekick asked to quit first
		systray.Quit()
	}()
	systray.Run(func() { a.onReady(ctx) }, func() { a.stop("tray loop ended") })
	return nil
}

// stop ends Sidekick and says why in uploader.log, so a stop that is not a crash (crash.log) is told from one.
func (a *app) stop(reason string) {
	a.stopOnce.Do(func() {
		if a.logger != nil {
			a.logger.Info("quitting", "reason", reason)
		}
	})
	if a.cancel != nil {
		a.cancel()
	}
}

func (a *app) onReady(ctx context.Context) {
	systray.SetTitle("")
	systray.SetTooltip("CR Sidekick")

	t := &a.tray
	t.status = systray.AddMenuItem("…", "")
	t.status.Disable()
	systray.AddSeparator()
	t.open = systray.AddMenuItem("", "")
	if !ui.Available {
		t.open.Hide()
	}
	t.launch = systray.AddMenuItem("", "")
	if !launchAvailable {
		t.launch.Hide()
	}
	t.upload = systray.AddMenuItem("", "")
	t.report = systray.AddMenuItem("", "")
	t.report.Disable()
	t.update = systray.AddMenuItem("", "")
	t.update.Hide()
	if nativeUpdaterAvailable() && !a.stateDebug {
		t.update.Show()
		startNativeUpdater()
	}
	systray.AddSeparator()
	t.quit = systray.AddMenuItem("", "")
	if ui.Available {
		// A left click opens the window; the menu stays on the right button.
		systray.SetOnTapped(func() { a.showWindow(ui.PageKeep) })
	}

	a.mu.Lock()
	a.ready = true
	a.mu.Unlock()
	a.render()

	if a.stateDebug {
		t.open.Hide()
		t.launch.Hide()
		t.upload.Hide()
		t.report.Hide()
		go a.runStateDebug(ctx)
		go func() {
			select {
			case <-ctx.Done():
			case <-t.quit.ClickedCh:
				a.stop("tray menu: Quit")
			}
		}()
		return
	}

	go a.refreshLoop(ctx)
	go a.engine.Run(ctx)
	go a.startup(ctx)
	go a.checkUpdate(ctx)
	go a.reportStatus(ctx)
	go a.checkAddon(ctx)
	if a.loot != nil {
		go a.loot.Run(ctx)
	}
	go a.refreshForeverLogsGuilds(ctx)

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.open.ClickedCh:
				a.showWindow(ui.PageKeep)
			case <-t.launch.ClickedCh:
				go a.LaunchGame()
			case <-t.upload.ClickedCh:
				a.engine.UploadNow()
			case <-t.report.ClickedCh:
				if u := a.current().ReportURL; u != "" {
					openURL(u)
				}
			case <-t.update.ClickedCh:
				go a.InstallUpdate()
			case <-t.quit.ClickedCh:
				a.stop("tray menu: Quit")
				return
			}
		}
	}()
}

const stateDebugInterval = 3 * time.Second

var stateDebugStatuses = []engine.Status{
	{State: engine.StateIdle, Detail: "Gray: Waiting for WoW"},
	{State: engine.StateNoLog, Detail: "Red: Combat logging not detected"},
	{State: engine.StateWaiting, Detail: "Orange: Combat logging started, waiting for data"},
	{State: engine.StateRecording, Detail: "Green: Combat log receiving data"},
	{State: engine.StateFinalizing, Detail: "Purple: Finalizing combat log"},
	{State: engine.StateUploading, Detail: "Blue: Uploading or retrying"},
	{State: engine.StateReconnect, Detail: "Yellow: Chronicle sign-in required"},
}

func (a *app) runStateDebug(ctx context.Context) {
	ticker := time.NewTicker(stateDebugInterval)
	defer ticker.Stop()
	for i := 0; ; i = (i + 1) % len(stateDebugStatuses) {
		a.onStatus(stateDebugStatuses[i])
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

const lastHeartbeatFile = "last-heartbeat.json"

func (a *app) writeLastHeartbeat(status sidekick.Status) error {
	if a.dataDir == "" {
		return nil
	}
	body, err := json.MarshalIndent(status, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	a.heartbeatMu.Lock()
	defer a.heartbeatMu.Unlock()
	return os.WriteFile(filepath.Join(a.dataDir, lastHeartbeatFile), body, 0o600)
}

const statusInterval = time.Minute

func (a *app) reportStatus(ctx context.Context) {
	ticker := time.NewTicker(statusInterval)
	defer ticker.Stop()
	for {
		a.reportStatusOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *app) reportStatusOnce(ctx context.Context) {
	// The status goes to Chronicle, which has nothing to do with uploads to Forever Logs.
	if a.cachedToken() == "" || a.target() != ui.TargetChronicle {
		return
	}
	token, err := a.accessToken(ctx)
	if err != nil {
		a.logger.Warn("Sidekick status authentication", "err", err)
		return
	}
	client := sidekick.Client{BaseURL: a.server, Token: token}
	st := a.store.Get()
	status := sidekickStatus(a.installs(), st.WoWLogFormats, st.Issues, a.installation.Platform, a.installation.Version, autostart.Enabled())
	status.ConfigHash = st.EffectiveConfigHash()
	if err := a.writeLastHeartbeat(status); err != nil {
		a.logger.Warn("write last heartbeat", "err", err)
	}
	response, err := client.Update(ctx, status)
	if err != nil {
		a.logger.Warn("Sidekick status update", "err", err)
		return
	}
	a.setSettingsURL(response.SettingsURL)
	changed, err := reconcileConfig(a.store, response)
	if err != nil {
		a.logger.Warn("apply Sidekick config", "err", err)
		return
	}
	if changed {
		a.logger.Info("synced Sidekick config", "config_hash", response.ConfigHash)
	}
}

func (a *app) viewSettings(ctx context.Context, open func(string)) {
	// Refresh first so Chronicle receives the latest local state and Sidekick
	// applies any pending managed config before the settings page loads.
	a.reportStatusOnce(ctx)
	a.mu.Lock()
	u := a.settingsURL
	a.mu.Unlock()
	if u != "" {
		open(u)
	}
}

func resolveSettingsURL(baseURL, ref string) string {
	if ref == "" {
		return ""
	}
	base, err := url.Parse(baseURL)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	u = base.ResolveReference(u)
	if u.Scheme != base.Scheme || !strings.EqualFold(u.Host, base.Host) {
		return ""
	}
	return u.String()
}

func (a *app) setSettingsURL(ref string) {
	u := resolveSettingsURL(a.server, ref)
	a.mu.Lock()
	changed := a.settingsURL != u
	a.settingsURL = u
	a.mu.Unlock()
	if changed {
		a.refreshUI()
	}
}

func reconcileConfig(st *store.Store, response sidekick.UpdateResponse) (bool, error) {
	if response.ConfigHash == st.Get().EffectiveConfigHash() || response.Config == nil {
		return false, nil
	}
	if response.ConfigHash == "" {
		return false, errors.New("Sidekick config response has no config hash")
	}
	if err := response.Config.Validate(); err != nil {
		return false, err
	}
	computedHash, err := sidekick.HashConfig(*response.Config)
	if err != nil {
		return false, fmt.Errorf("hash Sidekick config: %w", err)
	}
	if computedHash != response.ConfigHash {
		return false, fmt.Errorf("Sidekick config hash mismatch: computed %s, response has %s", computedHash, response.ConfigHash)
	}
	if err := st.Update(func(s *store.State) {
		s.Config = *response.Config
	}); err != nil {
		return false, err
	}
	return true, nil
}

// checkUpdate checks at launch and then once a day. Later checks are
// conditional GETs, so an unchanged release list costs one tiny request.
func (a *app) checkUpdate(ctx context.Context) {
	if nativeUpdaterAvailable() {
		return
	}
	checker := &update.Checker{Client: http.DefaultClient, URL: update.DefaultURL}
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		a.checkUpdateOnce(ctx, checker)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *app) checkUpdateOnce(ctx context.Context, checker *update.Checker) {
	rel, ok, err := checker.Check(ctx)
	if err != nil {
		a.logger.Warn("update check", "err", err)
		return
	}
	if !ok || !update.Newer(version, rel.Version) {
		return
	}
	a.mu.Lock()
	a.updateLink = rel.URL
	a.updateVersion = rel.Version
	a.mu.Unlock()
	a.render()
}

func (a *app) updateURL() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.updateLink
}

func (a *app) installUpdate(ctx context.Context, force bool) {
	a.mu.Lock()
	if a.updating {
		a.mu.Unlock()
		return
	}
	a.updating = true
	a.mu.Unlock()
	a.render()

	installer, err := update.NewInstaller()
	if err == nil {
		_, err = installer.InstallLatest(ctx, version, force)
	}
	if err == nil {
		err = restartSidekick()
	}
	if err != nil {
		a.logger.Warn("install update", "err", err)
		a.notify("CR Sidekick", "The update could not be installed. Open the release page to update manually.")
		a.mu.Lock()
		a.updating = false
		a.mu.Unlock()
		a.render()
		if page := a.updateURL(); page != "" {
			openURL(page)
		}
		return
	}
	a.stop("update installed, restarting")
}

func (a *app) setLogFormat(install wowdir.Install, format logformat.LogFormat) error {
	if !format.ValidSidekick() {
		return fmt.Errorf("unsupported Chronicle log format %q", format)
	}
	return a.store.Update(func(s *store.State) {
		if s.WoWLogFormats == nil {
			s.WoWLogFormats = map[string]logformat.LogFormat{}
		}
		s.WoWLogFormats[sidekick.DirectoryID(install.Dir)] = format
	})
}

// removeWoWFolder stops watching dir: the configured folder itself, or the configured folder it was found in.
// While the list is still automatic, the list becomes the detected folders without dir.
func (a *app) removeWoWFolder(dir string) {
	dir = filepath.Clean(dir)
	var forget []wowdir.Install
	err := a.store.Update(func(s *store.State) {
		if useAutomaticWoWFallback(*s) {
			for _, install := range a.installs() {
				if canonicalWoWPath(install.Dir) == canonicalWoWPath(dir) {
					forget = append(forget, install)
					continue
				}
				addWoWPath(s, install.Dir)
			}
			s.WoWPathsSet = true
		} else {
			for _, path := range configuredWoWPaths(*s) {
				installs, _ := wowdir.Resolve(path, a.layout)
				match := canonicalWoWPath(path) == canonicalWoWPath(dir)
				for _, install := range installs {
					if canonicalWoWPath(install.Dir) == canonicalWoWPath(dir) {
						match = true
					}
				}
				if match {
					removeWoWPath(s, path)
					forget = append(forget, installs...)
				}
			}
		}
		for _, install := range forget {
			delete(s.WoWLogFormats, sidekick.DirectoryID(install.Dir))
		}
	})
	if err != nil {
		a.logger.Error("remove wow folder", "path", dir, "err", err)
		return
	}
	a.refreshUI()
	go a.reportStatusOnce(a.ctx)
}

func (a *app) detectWoWFolders(ctx context.Context) {
	var added []string
	found := wowdir.Detect(wowdir.StandardRoots(), a.layout)
	if err := a.store.Update(func(s *store.State) {
		added = addDetectedWoWPaths(s, found, a.layout)
		rememberDetectedLogFormats(s, found)
	}); err != nil {
		a.logger.Error("save automatically detected wow folders", "err", err)
		a.notify("Chronicle", "Couldn't save automatically detected WoW folders.")
		return
	}
	a.logger.Info("wow detection", "found", len(found), "added", added)
	a.refreshUI()
	go a.reportStatusOnce(ctx)
	switch {
	case len(added) == 0:
		a.notify("Chronicle", "No additional WoW folders were found in common install locations.")
	case len(added) == 1:
		a.notify("Chronicle", "Added one automatically detected WoW folder.")
	default:
		a.notify("Chronicle", fmt.Sprintf("Added %d automatically detected WoW folders.", len(added)))
	}
}

func wowFolderError(err error) (title, message string) {
	var unsupported *wowdir.UnsupportedRealmError
	if errors.As(err, &unsupported) {
		return "Unsupported WoW server", fmt.Sprintf(
			"Sidekick found realmlist.wtf, but %q does not map to a Chronicle community yet. This folder was not added.",
			unsupported.Host,
		)
	}
	return "WoW folder not recognized", "Sidekick could not find a supported World of Warcraft client in that folder. This folder was not added."
}

func (a *app) chooseFolder(ctx context.Context) {
	path, err := zenity.SelectFile(
		zenity.Directory(),
		zenity.Title(a.t("dialog.folder")),
	)
	if err != nil {
		if err != zenity.ErrCanceled {
			a.logger.Error("folder picker", "err", err)
		}
		return
	}
	installs, err := wowdir.Resolve(path, a.layout)
	if err != nil {
		title, message := wowFolderError(err)
		l := a.language()
		if dialogErr := zenity.Error(i18n.Sentence(l, message), zenity.Title(i18n.Sentence(l, title))); dialogErr != nil && dialogErr != zenity.ErrCanceled {
			a.logger.Error("show wow folder error", "err", dialogErr)
		}
		return
	}
	path = filepath.Clean(path)
	if err := a.store.Update(func(s *store.State) {
		addWoWPath(s, path)
		rememberDetectedLogFormats(s, installs)
	}); err != nil {
		a.logger.Error("save wow path", "err", err)
		return
	}
	a.refreshUI()
	go a.reportStatusOnce(ctx)
}

func (a *app) current() engine.Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.status
}

func (a *app) onStatus(s engine.Status) {
	a.mu.Lock()
	was, first := gameRunning(a.status.State), !a.statusSeen
	a.status, a.statusSeen = s, true
	a.mu.Unlock()
	// The guild addon updates itself while no game runs: at launch once the engine has looked, and when the game
	// closes.
	if (first || was) && !gameRunning(s.State) {
		go a.autoUpdateAddon()
	}
	a.render()
}

// render shows the latest state in the tray and asks the window for a fresh State.
func (a *app) render() {
	defer a.refreshUI()
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.ready {
		return
	}
	l := a.language()
	s := a.status
	detail := i18n.Sentence(l, s.Detail)
	switch {
	case a.pairing:
		detail = pairingStatus(l, a.pairCode)
	case a.pairMsg != "":
		detail = i18n.Sentence(l, a.pairMsg)
	}
	setTrayIcon(trayIcon(s.State))
	systray.SetTooltip("CR Sidekick: " + detail)
	t := a.tray
	t.status.SetTitle(detail)
	t.quit.SetTitle(i18n.T(l, "tray.quit"))
	if a.stateDebug {
		return
	}
	t.open.SetTitle(i18n.T(l, "tray.open"))
	t.launch.SetTitle(i18n.T(l, "tray.launch"))
	if a.launching || gameRunning(s.State) {
		t.launch.Disable()
	} else {
		t.launch.Enable()
	}
	t.upload.SetTitle(i18n.T(l, "tray.upload"))
	t.report.SetTitle(i18n.T(l, "tray.report"))
	if s.ReportURL != "" {
		t.report.Enable()
	}
	switch {
	case nativeUpdaterAvailable():
		t.update.SetTitle(i18n.Sentence(l, "Check for updates…"))
	case a.updating:
		t.update.SetTitle(i18n.T(l, "app.updating"))
		t.update.Disable()
		t.update.Show()
	case a.updateVersion != "":
		t.update.SetTitle(i18n.T(l, "tray.update", a.updateVersion))
		t.update.Enable()
		t.update.Show()
	}
}

func pairingStatus(lang, code string) string {
	if code == "" {
		return i18n.T(lang, "pair.waiting")
	}
	return i18n.T(lang, "pair.code", code)
}

func ensureStartAtLoginDefault(st *store.Store, newState bool, executable func() (string, error), set func(bool, string) error) error {
	if st.Get().StartAtLoginInitialized {
		return nil
	}
	if newState {
		exe, err := executable()
		if err != nil {
			return err
		}
		if err := set(true, exe); err != nil {
			return err
		}
	}
	return st.Update(func(s *store.State) {
		s.StartAtLoginInitialized = true
	})
}

// startup refreshes the login entry and, on an interactive launch, opens the settings window.
func (a *app) startup(ctx context.Context) {
	if autostart.Enabled() {
		executable, err := os.Executable()
		if err == nil {
			err = autostart.Set(true, executable)
		}
		if err != nil {
			a.logger.Warn("refresh start at login", "err", err)
		}
	}
	if a.background {
		return
	}
	if ui.Available {
		a.showWindow(ui.PageKeep)
		return
	}
	_ = zenity.Info(
		i18n.Sentence(a.language(), "CR Sidekick started. Look for its icon in the system tray."),
		zenity.Title("CR Sidekick"),
		zenity.Context(ctx),
	)
}

func (a *app) pairClient() *pair.Client {
	return &pair.Client{
		BaseURL:        a.server,
		InstallationID: a.installation.ID, InstallationName: a.installation.Name,
		InstallationPlatform: a.installation.Platform, InstallationVersion: a.installation.Version,
	}
}

func (a *app) cachedToken() string {
	a.authMu.Lock()
	defer a.authMu.Unlock()
	if a.token == nil {
		return ""
	}
	return a.token.AccessToken
}

// accessToken returns a current access token. The lock serializes refresh-token
// rotation so two uploads cannot try to redeem the same refresh token.
func (a *app) accessToken(ctx context.Context) (string, error) {
	a.authMu.Lock()
	defer a.authMu.Unlock()
	if a.token == nil {
		return "", upload.ErrUnauthorized
	}
	next, err := a.pairClient().Refresh(ctx, a.token)
	if err != nil {
		if errors.Is(err, pair.ErrUnauthorized) {
			_ = store.DeleteToken()
			a.token = nil
			a.tokenDirty = false
			return "", upload.ErrUnauthorized
		}
		return "", err
	}
	changed := next.AccessToken != a.token.AccessToken || next.RefreshToken != a.token.RefreshToken || !next.Expiry.Equal(a.token.Expiry)
	a.token = next
	a.tokenDirty = a.tokenDirty || changed
	if a.tokenDirty {
		if err := store.SaveToken(next); err != nil {
			return "", fmt.Errorf("save refreshed OAuth token: %w", err)
		}
		a.tokenDirty = false
	}
	return next.AccessToken, nil
}

// connect runs the browser pairing flow.
func (a *app) connect(ctx context.Context) {
	pairCtx, cancel := context.WithCancel(ctx)
	a.mu.Lock()
	if a.pairing {
		a.mu.Unlock()
		cancel()
		return
	}
	a.pairing = true
	a.pairCancel = cancel
	a.pairCode = ""
	a.pairMsg = ""
	a.mu.Unlock()
	a.render()

	msg := a.pair(pairCtx)
	cancel()

	a.mu.Lock()
	a.pairing = false
	a.pairCancel = nil
	a.pairCode = ""
	a.pairMsg = msg
	a.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	a.render()
	a.engine.TokenChanged()
	go a.reportStatusOnce(ctx)
}

func (a *app) cancelPairing() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pairCancel != nil {
		a.pairCancel()
	}
}

// beginPairingCommit makes approval and cancellation mutually exclusive. Once
// it succeeds, a later Cancel connection click cannot discard an approved token.
func (a *app) beginPairingCommit(ctx context.Context) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() != nil {
		return false
	}
	a.pairCancel = nil
	return true
}

// pair returns a failure message, or "" when connected.
func (a *app) pair(ctx context.Context) string {
	c := a.pairClient()
	start, err := c.Start(ctx)
	if errors.Is(err, context.Canceled) {
		return "Pairing canceled"
	}
	if err != nil {
		a.logger.Error("OAuth device authorization", "err", err)
		a.notify("Chronicle", "Couldn't reach Chronicle. Check your connection and try again.")
		return "Couldn't reach Chronicle, try again"
	}
	if ctx.Err() != nil {
		return "Pairing canceled"
	}
	a.mu.Lock()
	a.pairCode = start.UserCode
	a.mu.Unlock()
	a.render()
	if ctx.Err() != nil {
		return "Pairing canceled"
	}
	openURL(pair.VerificationURL(start))

	outcome, token, err := c.Wait(ctx, start)
	if errors.Is(err, context.Canceled) {
		return "Pairing canceled"
	}
	if err != nil {
		a.logger.Warn("pair wait", "err", err)
	}
	switch {
	case outcome == pair.Approved && err == nil:
		if !a.beginPairingCommit(ctx) {
			return "Pairing canceled"
		}
		if err := store.SaveToken(token); err != nil {
			a.logger.Error("save OAuth token", "err", err)
			a.notify("Chronicle", "Couldn't save the sign-in to your keychain.")
			return "Couldn't save the sign-in"
		}
		a.authMu.Lock()
		a.token = token
		a.tokenDirty = false
		a.authMu.Unlock()
		a.notify("Chronicle", "Connected. Your logs will upload automatically.")
		return ""
	case outcome == pair.Denied:
		a.notify("Chronicle", "Pairing denied.")
		return "Pairing denied"
	default:
		a.notify("Chronicle", "Pairing expired, try again.")
		return "Pairing expired, try again"
	}
}

func (a *app) disconnect(ctx context.Context) {
	a.authMu.Lock()
	defer a.authMu.Unlock()
	if err := a.pairClient().Revoke(ctx, a.token); err != nil {
		a.logger.Warn("revoke OAuth token", "err", err)
	}
	if err := store.DeleteToken(); err != nil {
		a.logger.Error("delete OAuth token", "err", err)
		a.notify("Chronicle", "Couldn't remove the sign-in from your keychain.")
		return
	}
	a.token = nil
	a.tokenDirty = false
	a.mu.Lock()
	a.pairMsg = ""
	a.mu.Unlock()
	a.engine.TokenChanged()
}
