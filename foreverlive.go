package main

import (
	"context"
	"path/filepath"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/engine"
	"github.com/Danpiel/cr-sidekick/internal/flive"
	"github.com/Danpiel/cr-sidekick/internal/flogs"
	"github.com/Danpiel/cr-sidekick/internal/logformat"
	"github.com/Danpiel/cr-sidekick/internal/store"
	"github.com/Danpiel/cr-sidekick/internal/tenant"
	"github.com/Danpiel/cr-sidekick/internal/ui"
	"github.com/Danpiel/cr-sidekick/internal/watch"
)

// The live report: while WoW Forever runs, the log it writes goes to Forever Logs every few seconds, so the raid is
// on the site as it happens (internal/flive). The upload at game exit then sends nothing again: the live report
// has the log.

// newLive makes the live report manager; its state is live.json next to state.json.
func (a *app) newLive(layout tenant.Layout) *flive.Manager {
	games := map[string]*watch.Game{} // used by the manager's goroutine only
	return flive.New(flive.Config{
		API:       a.flogs,
		StatePath: filepath.Join(a.dataDir, "live.json"),
		Installs:  a.liveInstalls,
		Running: func(ctx context.Context, dir string) bool {
			game := games[dir]
			if game == nil {
				game = watch.NewGameForInstall(layout, nil)
				games[dir] = game
			}
			return game.Running(ctx, []string{dir})
		},
		Report:   a.liveReport,
		OnChange: a.render,
		Notify:   a.notify,
		Logger:   a.logger,
	})
}

// liveInstalls are the WoW Forever clients whose logs go live: none while automatic or live upload is off, Chronicle
// is chosen, or nobody is signed in to Forever Logs.
func (a *app) liveInstalls() []flive.Install {
	st := a.store.Get()
	if !liveUploadOn(st) || a.flogs == nil {
		return nil
	}
	if _, ok, _ := a.flogs.Account(); !ok {
		return nil
	}
	var out []flive.Install
	for _, in := range a.installs() {
		if logFormatForInstall(in, st.WoWLogFormats) != logformat.LogFormatV22Cleu {
			continue
		}
		globs := in.LogGlobs
		if len(globs) == 0 && in.LogDir != "" {
			globs = []string{filepath.Join(in.LogDir, watch.LiveLogName), filepath.Join(in.LogDir, "WoWCombatLog-*.txt")}
		}
		if len(globs) > 0 {
			out = append(out, flive.Install{Dir: in.Dir, Globs: globs})
		}
	}
	return out
}

func liveUploadOn(st store.State) bool {
	return st.AutoUploadOn && !st.LiveUploadOff && uploadTarget(st) == ui.TargetForeverLogs
}

// liveReport names a live report as the upload at exit names its report, under the same guild.
func (a *app) liveReport(path string) flogs.LiveStart {
	guildID, guildName := foreverLogsGuild(a.store.Get())
	start, ok := logStartTime(filepath.Base(path))
	if !ok {
		start = time.Now()
	}
	return flogs.LiveStart{Title: reportTitle(guildName, start), GuildID: guildID}
}

// reportURL is the report the window and the tray open: the live one during a raid, else the last upload's.
func (a *app) reportURL(s engine.Status) string {
	if a.live != nil {
		if url := a.live.Active(); url != "" {
			return url
		}
	}
	return s.ReportURL
}

// SetLiveUpload turns the live report on or off; a report that is live closes within seconds.
func (a *app) SetLiveUpload(on bool) {
	if err := a.store.Update(func(s *store.State) { s.LiveUploadOff = !on }); err != nil {
		a.logger.Error("save live upload", "err", err)
	}
	a.logger.Info("live upload", "on", on)
	a.refreshUI()
}
