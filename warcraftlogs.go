package main

import (
	"context"
	"path/filepath"
	"strconv"

	"github.com/Danpiel/cr-sidekick/internal/archon"
	"github.com/Danpiel/cr-sidekick/internal/engine"
	"github.com/Danpiel/cr-sidekick/internal/i18n"
	"github.com/Danpiel/cr-sidekick/internal/logformat"
	"github.com/Danpiel/cr-sidekick/internal/store"
	"github.com/Danpiel/cr-sidekick/internal/tenant"
	"github.com/Danpiel/cr-sidekick/internal/ui"
	"github.com/Danpiel/cr-sidekick/internal/watch"
	"github.com/Danpiel/cr-sidekick/internal/wcl"
)

// Warcraft Logs (forever.warcraftlogs.com) is a second site for WoW Forever logs, beside the one the engine
// uploads to. It has no upload API: the logs go through its own client, the Archon App, which Sidekick starts
// with a command and follows (internal/wcl, internal/archon). The sign-in, the game, the guild and the reports'
// visibility are Archon's own settings.

// archonApp is the real Archon App.
type archonApp struct{ procs watch.Procs }

func (archonApp) Find() (string, bool) { return archon.Find() }
func (a archonApp) Running(ctx context.Context) ([]int32, error) {
	return archon.Running(ctx, a.procs)
}
func (archonApp) Start(exe string, args []string) error { return archon.Start(exe, args) }
func (archonApp) Stop(pids []int32, force bool)         { archon.Stop(pids, force) }
func (archonApp) LogEnd() archon.Mark                   { return archon.End(archon.LogDirs()) }
func (archonApp) LogRead(from archon.Mark) ([]archon.Event, archon.Mark) {
	return archon.Read(archon.LogDirs(), from)
}

// With the site switched off nothing here touches Archon, not even to look for its process, and Sidekick starts it by
// itself only once Archon's log shows a sign-in.

// newWarcraftLogs makes the Warcraft Logs manager; its queue is wcl.json next to state.json.
func (a *app) newWarcraftLogs(layout tenant.Layout) *wcl.Manager {
	games := map[string]*watch.Game{} // used by the manager's goroutine only
	return wcl.New(wcl.Config{
		App:       archonApp{procs: watch.SystemProcs()},
		StatePath: filepath.Join(a.dataDir, "wcl.json"),
		Enabled:   func() bool { return a.store.Get().WarcraftLogsOn },
		Mode:      func() wcl.Mode { return warcraftLogsMode(a.store.Get()) },
		Installs:  a.warcraftLogsInstalls,
		GameRunning: func(ctx context.Context, dir string) bool {
			game := games[dir]
			if game == nil {
				game = watch.NewGameForInstall(layout, nil)
				games[dir] = game
			}
			return game.Running(ctx, []string{dir})
		},
		Notify:   a.notify,
		OnChange: a.render,
		Logger:   a.logger,
	})
}

// warcraftLogsMode is when the site gets the log. A live report starts by itself, so it needs automatic uploads.
func warcraftLogsMode(st store.State) wcl.Mode {
	if st.AutoUploadOn && st.WarcraftLogsMode == string(wcl.ModeLive) {
		return wcl.ModeLive
	}
	return wcl.ModeAfter
}

// warcraftLogsInstalls are the WoW Forever clients, with their combat logs.
func (a *app) warcraftLogsInstalls() []wcl.Install {
	st := a.store.Get()
	var out []wcl.Install
	for _, in := range a.installs() {
		if logFormatForInstall(in, st.WoWLogFormats) != logformat.LogFormatV22Cleu {
			continue
		}
		globs := in.LogGlobs
		if len(globs) == 0 && in.LogDir != "" {
			globs = []string{filepath.Join(in.LogDir, watch.LiveLogName), filepath.Join(in.LogDir, "WoWCombatLog-*.txt")}
		}
		if len(globs) > 0 {
			out = append(out, wcl.Install{Dir: in.Dir, Globs: globs})
		}
	}
	return out
}

// offerWarcraftLogs hands a log the engine is uploading to Warcraft Logs too. It is the finished log only: a
// snapshot taken while the game runs is followed by the whole log at exit, and Warcraft Logs gets that one.
func (a *app) offerWarcraftLogs(req engine.UploadRequest) {
	if a.wcl == nil || req.Fast || req.Source == "" || req.Size <= 0 {
		return
	}
	if a.logFormatForPath(req.Path) != logformat.LogFormatV22Cleu {
		return
	}
	key := req.SourceID
	if key == "" {
		key = filepath.Base(req.Source)
	}
	key += "-" + strconv.FormatInt(req.Size, 10)
	if _, err := a.wcl.Enqueue(req.Path, req.Source, key, req.Size); err != nil {
		a.logger.Error("queue the log for warcraft logs", "file", req.Source, "err", err)
	}
}

// ---- the window's sites --------------------------------------------------------------------------------------

// The sites' keys in the window.
const (
	siteMain         = "main" // the engine's site: Forever Logs or Chronicle
	siteWarcraftLogs = "warcraftlogs"
)

func modeOptions(l string) []ui.Option {
	return []ui.Option{
		{Value: string(wcl.ModeLive), Label: i18n.T(l, "site.mode.live")},
		{Value: string(wcl.ModeAfter), Label: i18n.T(l, "site.mode.after")},
	}
}

// sites are the places logs go to, each with what is happening there.
func (a *app) sites(l string, st store.State, status engine.Status, ch ui.Chronicle) []ui.Site {
	return []ui.Site{a.mainSite(l, st, status, ch), a.warcraftLogsSite(l, st)}
}

// mainSite is the engine's site.
func (a *app) mainSite(l string, st store.State, status engine.Status, ch ui.Chronicle) ui.Site {
	forever := ch.Target == ui.TargetForeverLogs
	s := ui.Site{Key: siteMain, Name: "Chronicle", Host: ch.Site, On: true, ReportURL: status.ReportURL}
	if forever {
		s.Name = "Forever Logs"
		if st.AutoUploadOn { // the choice is when a log goes up by itself
			s.Modes = modeOptions(l)
			s.Mode = string(wcl.ModeAfter)
			if !st.LiveUploadOff {
				s.Mode = string(wcl.ModeLive)
			}
		}
	}
	liveURL := ""
	if forever && a.live != nil {
		liveURL = a.live.Active()
	}
	switch {
	case !ch.Connected && !st.AutoUploadOn:
		s.On, s.State, s.Detail = false, ui.SiteOff, i18n.T(l, "site.off")
	case !ch.Connected:
		s.State, s.Detail = ui.SiteSignIn, i18n.T(l, "site.signIn")
	case liveURL != "":
		s.State, s.Detail, s.ReportURL = ui.SiteLive, i18n.T(l, "site.live"), liveURL
	case status.State == engine.StateUploading || status.State == engine.StateFinalizing:
		s.State, s.Detail = ui.SiteUploading, i18n.Sentence(l, status.Detail)
	case !st.AutoUploadOn:
		s.State, s.Detail = ui.SiteOff, i18n.T(l, "site.manual")
	case s.Mode == string(wcl.ModeLive):
		s.State, s.Detail = ui.SiteReady, i18n.T(l, "site.readyLive")
	default:
		s.State, s.Detail = ui.SiteReady, i18n.T(l, "site.readyAfter")
	}
	if (s.State == ui.SiteReady || s.State == ui.SiteOff) && ch.Connected && status.State == engine.StateUploaded {
		s.State, s.Detail = ui.SiteDone, i18n.Sentence(l, status.Detail)
	}
	return s
}

// warcraftLogsSite is Warcraft Logs, through the Archon App.
func (a *app) warcraftLogsSite(l string, st store.State) ui.Site {
	s := ui.Site{
		Key: siteWarcraftLogs, Name: wcl.Name, Host: hostOf(archon.BaseURL), Via: "Archon App",
		Switch: true, On: st.WarcraftLogsOn, Hint: i18n.T(l, "site.wcl.hint"),
	}
	if !s.On || a.wcl == nil {
		s.State, s.Detail = ui.SiteOff, i18n.T(l, "site.wcl.off")
		return s
	}
	if st.AutoUploadOn {
		s.Modes, s.Mode = modeOptions(l), string(warcraftLogsMode(st))
	}
	ws := a.wcl.Status()
	s.ReportURL, s.At, s.File, s.Queued = ws.ReportURL, ws.At, ws.File, ws.Queued
	s.Detail = i18n.Sentence(l, ws.Detail)
	s.Action, s.ActionLabel = "open", i18n.T(l, "site.wcl.open")
	switch ws.State {
	case wcl.NoApp:
		s.State = ui.SiteSignIn
		s.Chip = i18n.T(l, "site.wcl.noApp")
		s.Action, s.ActionLabel = "install", i18n.T(l, "site.wcl.install")
	case wcl.Blocked:
		s.State = ui.SiteWaiting
		s.Action, s.ActionLabel = "close", i18n.T(l, "site.wcl.close")
	case wcl.Starting:
		s.State, s.Detail, s.Action = ui.SiteUploading, i18n.T(l, "site.wcl.starting"), ""
		s.Chip = i18n.T(l, "site.wcl.startingChip")
	case wcl.SignIn: // with Archon closed the button opens it for the sign-in
		s.State = ui.SiteSignIn
	case wcl.Uploading:
		s.State, s.Detail, s.Action = ui.SiteUploading, i18n.T(l, "site.wcl.uploading"), ""
	case wcl.Live:
		s.State, s.Detail, s.Action = ui.SiteLive, i18n.T(l, "site.wcl.live"), ""
	case wcl.Failed:
		s.State = ui.SiteError
	case wcl.Done:
		s.State, s.Detail = ui.SiteDone, i18n.T(l, "site.wcl.done")
	default:
		s.State = ui.SiteReady
		s.Detail = i18n.T(l, "site.readyAfter")
		if !st.AutoUploadOn {
			s.Detail = i18n.T(l, "site.manual")
		}
		if s.Mode == string(wcl.ModeLive) {
			s.Detail = i18n.T(l, "site.wcl.readyLive")
		}
	}
	// An Archon that is open takes no command: with nothing in hand, offer to close it rather than to open it.
	if ws.AppOpen && s.Action == "open" {
		s.Action, s.ActionLabel = "", ""
	}
	return s
}

// ---- ui.Actions ----------------------------------------------------------------------------------------------

// SetSite switches a site on or off; only Warcraft Logs has a switch.
func (a *app) SetSite(key string, on bool) {
	if key != siteWarcraftLogs {
		return
	}
	if err := a.store.Update(func(s *store.State) { s.WarcraftLogsOn = on }); err != nil {
		a.logger.Error("save warcraft logs switch", "err", err)
	}
	a.logger.Info("warcraft logs", "on", on)
	if a.wcl != nil {
		a.wcl.Wake()
	}
	a.refreshUI()
}

// SetSiteMode chooses when a site gets the log: live during the game, or after it.
func (a *app) SetSiteMode(key, mode string) {
	live := mode == string(wcl.ModeLive)
	switch key {
	case siteMain:
		a.SetLiveUpload(live)
	case siteWarcraftLogs:
		if err := a.store.Update(func(s *store.State) { s.WarcraftLogsMode = mode }); err != nil {
			a.logger.Error("save warcraft logs mode", "err", err)
		}
		a.logger.Info("warcraft logs mode", "mode", mode)
		if a.wcl != nil {
			a.wcl.Wake()
		}
		a.refreshUI()
	}
}

// SiteAction is a site's own button: for Warcraft Logs it gets, opens or closes the Archon App.
func (a *app) SiteAction(key, action string) {
	if key != siteWarcraftLogs || a.wcl == nil {
		return
	}
	switch action {
	case "install":
		openURL(archon.DownloadURL)
	case "open":
		if err := a.wcl.OpenApp(); err != nil {
			a.logger.Error("open archon", "err", err)
			a.notify(wcl.Name, "Couldn't start the Archon App.")
		}
	case "close":
		a.wcl.CloseApp()
	}
	a.refreshUI()
}
