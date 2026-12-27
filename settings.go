package main

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/autostart"
	"github.com/Danpiel/cr-sidekick/internal/engine"
	"github.com/Danpiel/cr-sidekick/internal/flogs"
	"github.com/Danpiel/cr-sidekick/internal/i18n"
	"github.com/Danpiel/cr-sidekick/internal/logformat"
	"github.com/Danpiel/cr-sidekick/internal/store"
	"github.com/Danpiel/cr-sidekick/internal/ui"
	"github.com/Danpiel/cr-sidekick/internal/wowdir"
)

// The settings window: its State, rebuilt off the UI thread, and the Actions it calls.

var _ ui.Actions = (*app)(nil)

// openRefresh is how often an open window's State is rebuilt anyway, for log sizes and "2 min ago".
const openRefresh = 5 * time.Second

// showWithin is how long an opening window waits for a fresh State before it shows what is known.
const showWithin = 300 * time.Millisecond

// showWindow opens the settings window on page, or brings it to the front. It never blocks: the tray's click calls it
// on the tray's own thread, and a State is built from the disks.
func (a *app) showWindow(page ui.Page) {
	if a.win == nil {
		return
	}
	go func() {
		fresh := make(chan struct{})
		go func() {
			a.rebuildState()
			close(fresh)
			a.win.Refresh()
		}()
		select {
		case <-fresh:
		case <-time.After(showWithin):
		}
		a.win.Show(page)
	}()
}

// windowFailed tells that the window could not be opened or lost its graphics device; Sidekick goes on in the tray.
func (a *app) windowFailed(err error) {
	a.logger.Error("settings window", "err", err)
	a.notify("CR Sidekick", a.t("dialog.windowFailed"))
}

// refreshUI asks for a fresh window State; it never blocks.
func (a *app) refreshUI() {
	select {
	case a.dirty <- struct{}{}:
	default:
	}
}

// refreshLoop rebuilds the window's State when something changed, and every few seconds while the window is open.
func (a *app) refreshLoop(ctx context.Context) {
	tick := time.NewTicker(openRefresh)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.dirty:
		case <-tick.C:
			if a.win == nil || !a.win.IsOpen() {
				continue
			}
		}
		if a.win != nil && a.win.IsOpen() {
			a.rebuildState()
			a.win.Refresh()
		}
	}
}

func (a *app) rebuildState() {
	a.buildMu.Lock()
	defer a.buildMu.Unlock()
	s := a.buildState()
	a.snapMu.Lock()
	a.snap = s
	a.snapMu.Unlock()
}

// uiState is the window's State; it is called for every frame.
func (a *app) uiState() ui.State {
	a.snapMu.Lock()
	defer a.snapMu.Unlock()
	return a.snap
}

func (a *app) buildState() ui.State {
	st := a.store.Get()
	l := a.language()
	a.mu.Lock()
	status := a.status
	s := ui.State{
		Lang:          l,
		Version:       version,
		UpdateVersion: a.updateVersion,
		Updating:      a.updating,
		Engine:        ui.Engine{State: ui.EngineState(status.State), Detail: status.Detail},
		Game:          ui.Game{Running: gameRunning(status.State), Starting: a.launching},
		ReportURL:     a.reportURL(status),
		Chronicle: ui.Chronicle{
			Target:  uploadTarget(st),
			Targets: targetOptions(l),
			Pairing: a.pairing,
			Code:    a.pairCode,
			Message: a.pairMsg,
			Site:    hostOf(a.server),
		},
	}
	a.mu.Unlock()
	s.StartAtLogin = autostart.Enabled()
	s.SelfUpdate = !nativeUpdaterAvailable()
	s.AutoUpdate = !st.AppAutoUpdateOff
	s.AutoUpload, s.UploadDeclined = st.AutoUploadOn, st.AutoUploadOff
	s.LiveUpload = !st.LiveUploadOff
	if s.Chronicle.Target == ui.TargetForeverLogs {
		a.foreverLogsState(l, st, &s.Chronicle)
		s.Chronicle.Connected = s.Chronicle.Connected && status.State != engine.StateReconnect
	} else {
		s.Chronicle.Connected = a.cachedToken() != "" && status.State != engine.StateReconnect && !s.Chronicle.Pairing
	}

	formats := make([]ui.Option, 0, len(logformat.SidekickFormats()))
	for _, f := range logformat.SidekickFormats() {
		label := f.Label()
		if key := "format." + string(f); i18n.Has(l, key) {
			label = i18n.T(l, key)
		}
		formats = append(formats, ui.Option{Value: string(f), Label: label})
	}
	installs, looked := a.installsWithin(showWithin)
	s.Searching = !looked
	s.SetupHidden = st.SetupHidden
	if launchAvailable {
		if target, ok := launchTarget(installs, st.WoWLogFormats); ok {
			s.Game.Dir = target.Dir
		}
	}
	for _, install := range installs {
		format := logFormatForInstall(install, st.WoWLogFormats)
		f := ui.Folder{
			Path:    install.Dir,
			Flavor:  install.Flavor,
			Client:  format.Label(),
			Format:  string(format),
			Formats: formats,
			Log:     newestLog(install, st.Uploaded),
			Forever: format == logformat.LogFormatV22Cleu,
		}
		if f.Client == "Unknown" {
			f.Client = ""
		}
		if f.Flavor == f.Client {
			f.Flavor = ""
		}
		baseURL := install.BaseURL
		if a.uploadOverride != "" {
			baseURL = a.uploadOverride
		}
		if baseURL != "" {
			f.Sites = []ui.Link{{Label: hostOf(baseURL), URL: baseURL}}
		}
		if f.Forever {
			f.Addon = a.addonState(install.Dir)
		}
		s.Folders = append(s.Folders, f)
	}
	// Logs go to each folder's own site; the sign-in server is only the fallback for an empty list.
	var sites []string
	for _, f := range s.Folders {
		for _, l := range f.Sites {
			if !slices.Contains(sites, l.Label) {
				sites = append(sites, l.Label)
			}
		}
	}
	if len(sites) > 0 {
		s.Chronicle.Site = strings.Join(sites, ", ")
	}
	s.Sites = a.sites(l, st, status, s.Chronicle)
	s.Guild = a.guildState(st)
	return s
}

// newestLog is the install's most recently written combat log.
func newestLog(install wowdir.Install, uploaded map[string]int64) *ui.LogFile {
	globs := install.LogGlobs
	if len(globs) == 0 {
		globs = wowdir.WoWCombatLogGlobs(install.Dir)
	}
	var best *ui.LogFile
	for _, g := range globs {
		matches, _ := filepath.Glob(g)
		for _, m := range matches {
			fi, err := os.Stat(m)
			if err != nil || fi.IsDir() {
				continue
			}
			if best == nil || fi.ModTime().After(best.Modified) {
				best = &ui.LogFile{Name: m, Size: fi.Size(), Modified: fi.ModTime(), Uploaded: uploaded[m]}
			}
		}
	}
	return best
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	return u.Host
}

// ---- ui.Actions --------------------------------------------------------------------------------------------------

func (a *app) SetLanguage(lang string) {
	lang = i18n.Normalize(lang)
	if err := a.store.Update(func(s *store.State) { s.Language = lang }); err != nil {
		a.logger.Error("save language", "err", err)
	}
	a.lang.Store(lang)
	a.render()
}

func (a *app) SetStartAtLogin(on bool) {
	exe, err := os.Executable()
	if err == nil {
		err = autostart.Set(on, exe)
	}
	if err != nil {
		a.logger.Error("start at login", "err", err)
		a.notify("CR Sidekick", "Couldn't change the start-at-login setting.")
	}
	a.refreshUI()
	go a.reportStatusOnce(a.ctx)
}

func (a *app) InstallUpdate() {
	if nativeUpdaterAvailable() {
		checkNativeUpdater()
		return
	}
	a.installUpdate(a.ctx, false, false)
}

// SetAutoUpdate switches Sidekick's automatic updates on this computer; on, a newer version already found is
// installed right away.
func (a *app) SetAutoUpdate(on bool) {
	if err := a.store.Update(func(s *store.State) { s.AppAutoUpdateOff = !on }); err != nil {
		a.logger.Error("save automatic update", "err", err)
	}
	a.logger.Info("automatic Sidekick update", "on", on)
	a.refreshUI()
	if on {
		go a.autoInstallUpdate()
	}
}

func (a *app) OpenDiagnostics() {
	if err := openDirectory(a.dataDir); err != nil {
		a.logger.Error("open log folder", "err", err)
		a.notify("CR Sidekick", "Couldn't open the Sidekick log folder.")
	}
}

func (a *app) OpenURL(u string) { openURL(u) }

// HideSetup puts the first steps away for good.
func (a *app) HideSetup() {
	if err := a.store.Update(func(s *store.State) { s.SetupHidden = true }); err != nil {
		a.logger.Error("save hidden first steps", "err", err)
	}
	a.refreshUI()
}

// ConnectChronicle signs in to the chosen site; the Chronicle* actions all follow the upload target.
func (a *app) ConnectChronicle() {
	if a.target() == ui.TargetForeverLogs {
		a.connectForeverLogs(a.ctx)
		return
	}
	a.connect(a.ctx)
}

func (a *app) CancelChronicle() {
	if a.target() == ui.TargetForeverLogs {
		a.cancelForeverLogs()
		return
	}
	a.cancelPairing()
}

func (a *app) DisconnectChronicle() {
	if a.target() == ui.TargetForeverLogs {
		a.disconnectForeverLogs(a.ctx)
	} else {
		a.disconnect(a.ctx)
	}
	a.render()
}

func (a *app) SetTarget(target string) { a.setTarget(target) }

func (a *app) SetGuild(id string) { a.setForeverLogsGuild(id) }

func (a *app) ChronicleSettings() {
	if a.target() == ui.TargetForeverLogs {
		openURL(flogs.BaseURL)
		return
	}
	a.viewSettings(a.ctx, openURL)
	a.mu.Lock()
	missing := a.settingsURL == ""
	a.mu.Unlock()
	if missing {
		openURL(a.server)
	}
}

func (a *app) UploadNow() { a.engine.UploadNow() }

// SetAutoUpload lets logs go up by themselves, live ones too, or stops it: only the user switches it on.
func (a *app) SetAutoUpload(on bool) {
	if err := a.store.Update(func(s *store.State) { s.AutoUploadOn, s.AutoUploadOff = on, !on }); err != nil {
		a.logger.Error("save auto upload", "err", err)
	}
	a.logger.Info("automatic upload", "on", on)
	if a.wcl != nil {
		a.wcl.Wake()
	}
	a.refreshUI()
}

// signedInForLogs tells whether the site logs go to has a sign-in on this computer.
func (a *app) signedInForLogs() (bool, error) {
	if a.target() == ui.TargetForeverLogs {
		_, ok, err := a.flogs.Account()
		return ok, err
	}
	return a.cachedToken() != "", nil
}

// ensureAutoUploadOptIn brings a state from before 0.41.0, when automatic uploads were on unless switched off, to the
// opt-in: they stay on for a user who had signed in to the log site and so has been uploading, and are off for
// everybody else until they switch them on.
func ensureAutoUploadOptIn(st *store.Store, newState bool, signedIn func() (bool, error)) error {
	s := st.Get()
	if s.AutoUploadOptIn {
		return nil
	}
	on := false
	if !newState && !s.AutoUploadOff {
		var err error
		if on, err = signedIn(); err != nil {
			return err
		}
	}
	return st.Update(func(s *store.State) { s.AutoUploadOn, s.AutoUploadOptIn = on, true })
}

func (a *app) AddFolder() { a.chooseFolder(a.ctx) }

func (a *app) DetectFolders() { a.detectWoWFolders(a.ctx) }

func (a *app) RemoveFolder(dir string) { a.removeWoWFolder(dir) }

func (a *app) SetFormat(dir, format string) {
	if err := a.setLogFormat(wowdir.Install{Dir: dir}, logformat.LogFormat(format)); err != nil {
		a.logger.Error("save WoW client format", "path", dir, "err", err)
		return
	}
	a.refreshUI()
	go a.reportStatusOnce(a.ctx)
	if a.loot != nil {
		a.loot.SyncNow()
	}
}
