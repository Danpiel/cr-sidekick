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
	"github.com/Danpiel/cr-sidekick/internal/flive"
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
	"github.com/Danpiel/cr-sidekick/internal/wcl"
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
	// archiveInstalls are the WoW folders whose archive the start has moved to its new name (leaveOldNames).
	archiveInstalls []string
	// finder looks for WoW on this computer while the folder list is automatic.
	finder wowFinder

	// win is the settings window; nil in tests.
	win *ui.Window
	// lang is the interface language, an i18n code.
	lang atomic.Value
	// dirty asks refreshLoop to rebuild the window's State.
	dirty chan struct{}
	// snap is the window's State, rebuilt by refreshLoop so a frame never waits on the disk.
	snapMu sync.Mutex
	snap   ui.State
	// buildMu keeps one rebuild of the State at a time, so an older one never replaces a newer one.
	buildMu sync.Mutex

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

	// updateDeferred is set when an automatic update waited for an upload or another job to finish; onStatus tries
	// again once the engine is quiet.
	updateDeferred bool
	// updateFailed is the version whose automatic install failed and was reported, so the notice shows once.
	updateFailed string

	// flogs is the sign-in to Forever Logs; flogsPairing is set while its browser sign-in runs.
	flogs        *flogs.Session
	flogsPairing bool
	flogsCancel  context.CancelFunc
	flogsMsg     string // the last sign-in outcome, shown until the next attempt
	// live streams the log the game writes to a live report on Forever Logs.
	live *flive.Manager
	// wcl sends the logs to Warcraft Logs through the Archon App.
	wcl *wcl.Manager

	// authMu is held while a token is refreshed over the network; tokenView is the access token as last seen, for
	// callers that must not wait for that.
	authMu      sync.Mutex
	tokenView   atomic.Pointer[string]
	token       *oauth2.Token
	heartbeatMu sync.Mutex
	tokenDirty  bool

	// loot is the guild sync with the Chain Reaction site, separate from Chronicle.
	loot *crloot.Service
	// siteURL is the guild site, for the news of addon releases (releasesignal.go); releaseKick makes that connection
	// come back with what Sidekick has now.
	siteURL     string
	releaseKick chan struct{}
	// addonNews is what the site's news of a new addon does (nil: checkAddonOnce); tests set it.
	addonNews func(context.Context)

	// The guild addon: its newest release, and installs in flight, failed or waiting for the game to close (with the
	// version that waits) by Forever folder.
	addonMu       sync.Mutex
	addonRelease  addon.Release
	addonChecking bool
	addonBusy     map[string]bool
	addonErr      map[string]string
	addonStaged   map[string]string
	// addonAutoMu keeps one automatic update pass at a time.
	addonAutoMu sync.Mutex
	// addonPkg is the newest release downloaded and checked, kept until it is installed everywhere.
	addonPkgMu sync.Mutex
	addonPkg   *addon.Package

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
		// A left click opens the window; the menu stays on the right button. This runs on the tray's own thread:
		// showWindow must not block, or the tray icon and its menu stop answering.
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

	go a.watchFreeze(ctx)
	go a.refreshLoop(ctx)
	go a.engine.Run(ctx)
	go a.startup(ctx)
	go a.leaveOldNames(ctx)
	go a.checkUpdate(ctx)
	go a.reportStatus(ctx)
	go a.checkAddon(ctx)
	go a.listenReleases(ctx)
	if a.loot != nil {
		go a.loot.Run(ctx)
	}
	go a.refreshForeverLogsGuilds(ctx)

	go listenInstance(ctx, func() { a.showWindow(ui.PageKeep) }, func() { a.stop("asked to quit by another process") })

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
				if u := a.reportURL(a.current()); u != "" {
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

// updateCheckEvery is how often Sidekick looks for a newer version of itself after the check at launch. Later checks
// are conditional GETs, so an unchanged release list costs one tiny request that GitHub does not count against its
// rate limit.
const updateCheckEvery = 4 * time.Hour

// updateMarker, in the data folder, carries an installed update across the restart: the new process tells what was
// installed (announceUpdate).
const updateMarker = "update-installed.json"

// checkUpdate checks at launch and then every updateCheckEvery.
func (a *app) checkUpdate(ctx context.Context) {
	if nativeUpdaterAvailable() {
		return
	}
	checker := &update.Checker{Client: http.DefaultClient, URL: update.DefaultURL}
	t := time.NewTicker(updateCheckEvery)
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
	a.autoInstallUpdate()
}

func (a *app) updateURL() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.updateLink
}

// autoUpdate is what an automatic Sidekick update does now.
type autoUpdate int

const (
	autoUpdateSkip    autoUpdate = iota // nothing newer, a build that cannot replace itself, or the switch is off
	autoUpdateWait                      // Sidekick is busy; try again when it is quiet
	autoUpdateInstall                   // install and restart now
)

// decideAutoUpdate decides the automatic update from the running version to latest. A development build never
// replaces itself, and on macOS Sparkle updates the app. A restart would cut short an upload, an addon install, a
// sign-in or a game launch, so with one under way (busy) it waits.
func decideAutoUpdate(current, latest string, off, native, busy bool) autoUpdate {
	switch {
	case off || native || current == "" || current == "dev" || !update.Newer(current, latest):
		return autoUpdateSkip
	case busy:
		return autoUpdateWait
	}
	return autoUpdateInstall
}

// engineBusy reports whether the engine is finishing or uploading a log, which a restart would interrupt.
func engineBusy(s engine.State) bool {
	return s == engine.StateFinalizing || s == engine.StateUploading
}

// autoInstallUpdate installs the newer version checkUpdate found and restarts into it, unless the switch is off.
// While Sidekick is busy it waits: onStatus calls it again once the engine is quiet, and the next check does anyway.
func (a *app) autoInstallUpdate() {
	if a.stateDebug {
		return
	}
	busy := a.guildBusy()
	off := a.store.Get().AppAutoUpdateOff
	a.mu.Lock()
	latest := a.updateVersion
	busy = busy || a.occupied()
	decision := decideAutoUpdate(version, latest, off, nativeUpdaterAvailable(), busy)
	a.updateDeferred = decision == autoUpdateWait
	a.mu.Unlock()
	if decision != autoUpdateInstall {
		return
	}
	a.logger.Info("installing the Sidekick update by itself", "from", version, "to", latest)
	a.installUpdate(a.ctx, false, true)
}

// guildBusy reports whether an addon install or the guild site's sign-in is under way.
func (a *app) guildBusy() bool {
	a.addonMu.Lock()
	busy := len(a.addonBusy) > 0
	a.addonMu.Unlock()
	return busy || (a.loot != nil && a.loot.Status().State == crloot.StatePairing)
}

// occupied reports whether something else is under way that a restart would cut short. The caller holds a.mu.
func (a *app) occupied() bool {
	return a.updating || a.pairing || a.flogsPairing || a.launching || engineBusy(a.status.State)
}

// installUpdate installs the newest signed release and restarts into it. auto marks an update Sidekick started by
// itself: a failure is told once per version and opens no browser, and the Update button stays for another try.
func (a *app) installUpdate(ctx context.Context, force, auto bool) {
	a.mu.Lock()
	if a.updating {
		a.mu.Unlock()
		return
	}
	a.updating = true
	a.mu.Unlock()
	a.render()

	// Without a limit a stalled download would leave the button on "Updating…" for good.
	ctx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()
	installer, err := update.NewInstaller()
	installed := ""
	if err == nil {
		installed, err = installer.InstallLatest(ctx, version, force)
	}
	if err == nil {
		a.writeUpdateMarker(installed)
		err = restartSidekick(a.win != nil && a.win.IsOpen())
	}
	if err != nil {
		a.logger.Warn("install update", "auto", auto, "err", err)
		a.mu.Lock()
		a.updating = false
		failed := a.updateVersion
		tell := !auto || a.updateFailed != failed
		if auto {
			a.updateFailed = failed
		}
		a.mu.Unlock()
		a.render()
		switch {
		case !auto:
			a.notify("CR Sidekick", "The update could not be installed. Open the release page to update manually.")
			if page := a.updateURL(); page != "" {
				openURL(page)
			}
		case tell:
			notify("CR Sidekick", a.t("dialog.updateFailed", failed))
		}
		return
	}
	a.stop("update installed, restarting")
}

// installTimeout bounds the download and install of a Sidekick update.
const installTimeout = 10 * time.Minute

// updateNote is the content of updateMarker.
type updateNote struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// writeUpdateMarker records that version to is installed, for the restarted Sidekick to tell.
func (a *app) writeUpdateMarker(to string) {
	if err := writeUpdateNote(a.dataDir, updateNote{From: version, To: to}); err != nil {
		a.logger.Warn("record the installed update", "err", err)
	}
}

func writeUpdateNote(dir string, note updateNote) error {
	if dir == "" || note.To == "" {
		return nil
	}
	body, err := json.Marshal(note)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, updateMarker), body, 0o600)
}

// takeUpdateNote reads and removes the marker in dir; ok is false when there is none, or when it names another
// version than current (the restart did not land on it).
func takeUpdateNote(dir, current string) (updateNote, bool) {
	if dir == "" {
		return updateNote{}, false
	}
	path := filepath.Join(dir, updateMarker)
	body, err := os.ReadFile(path)
	if err != nil {
		return updateNote{}, false
	}
	_ = os.Remove(path)
	var note updateNote
	if json.Unmarshal(body, &note) != nil || note.To != current {
		return updateNote{}, false
	}
	return note, true
}

// announceUpdate tells, once, which version an update installed, when this is that version.
func (a *app) announceUpdate() {
	note, ok := takeUpdateNote(a.dataDir, version)
	if !ok {
		return
	}
	a.logger.Info("Sidekick updated", "from", note.From, "to", note.To)
	notify("CR Sidekick", a.t("dialog.updated", note.To))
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
//
// The folders are looked up before the store is changed, never inside store.Update: the look-up reads the store, whose
// lock Update holds, and that froze Sidekick for good; and it reads the disks, which every other reader would wait for.
func (a *app) removeWoWFolder(dir string) {
	key := canonicalWoWPath(filepath.Clean(dir))
	st := a.store.Get()
	automatic := useAutomaticWoWFallback(st)
	var keep, drop []string
	var forget []wowdir.Install
	if automatic {
		for _, install := range a.installs() {
			if canonicalWoWPath(install.Dir) == key {
				forget = append(forget, install)
				continue
			}
			keep = append(keep, install.Dir)
		}
	} else {
		for _, path := range configuredWoWPaths(st) {
			installs, _ := wowdir.Resolve(path, a.layout)
			match := canonicalWoWPath(path) == key
			for _, install := range installs {
				match = match || canonicalWoWPath(install.Dir) == key
			}
			if match {
				drop = append(drop, path)
				forget = append(forget, installs...)
			}
		}
	}
	err := a.store.Update(func(s *store.State) {
		if automatic {
			for _, path := range keep {
				addWoWPath(s, path)
			}
			s.WoWPathsSet = true
		}
		for _, path := range drop {
			removeWoWPath(s, path)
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
	found := a.detectWoW()
	st := a.store.Get()
	added := addDetectedWoWPaths(&st, found, a.layout) // on a copy: it reads the disks (see removeWoWFolder)
	if err := a.store.Update(func(s *store.State) {
		for _, path := range added {
			addWoWPath(s, path)
		}
		rememberDetectedLogFormats(s, found)
	}); err != nil {
		a.logger.Error("save automatically detected wow folders", "err", err)
		a.notify("CR Sidekick", "Couldn't save automatically detected WoW folders.")
		return
	}
	a.logger.Info("wow detection", "found", len(found), "added", added)
	a.refreshUI()
	go a.reportStatusOnce(ctx)
	switch {
	case len(added) == 0:
		a.notify("CR Sidekick", "No additional WoW folders were found in common install locations.")
	case len(added) == 1:
		a.notify("CR Sidekick", "Added one automatically detected WoW folder.")
	default:
		a.notify("CR Sidekick", fmt.Sprintf("Added %d automatically detected WoW folders.", len(added)))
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
	retryUpdate := a.updateDeferred && !engineBusy(s.State)
	a.mu.Unlock()
	// The guild addon's automatic update runs at launch once the engine has looked for the game, and when the game
	// closes: it installs what waited for the game to close, and copies the old addon's saved data to its new name.
	if (first || was) && !gameRunning(s.State) {
		go a.autoUpdateAddon()
	}
	if retryUpdate {
		go a.autoInstallUpdate() // an automatic update waited for the upload to end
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
	if a.reportURL(s) != "" {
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

// startup tells about an update that just restarted Sidekick, refreshes the login entry and, on an interactive
// launch, opens the settings window.
func (a *app) startup(ctx context.Context) {
	a.announceUpdate()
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
	if !a.authMu.TryLock() {
		// A refresh or a sign-out is under way, which may take as long as the network does.
		if seen := a.tokenView.Load(); seen != nil {
			return *seen
		}
		a.authMu.Lock()
	}
	defer a.authMu.Unlock()
	token := ""
	if a.token != nil {
		token = a.token.AccessToken
	}
	a.tokenView.Store(&token)
	return token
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
		if a.store.Get().AutoUploadOn {
			a.notify("Chronicle", "Connected. Your logs will upload automatically.")
		} else {
			a.notify("Chronicle", "Connected. Switch on automatic upload in Sidekick to send your logs.")
		}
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
