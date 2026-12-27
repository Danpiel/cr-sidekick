package main

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/engine"
	"github.com/Danpiel/cr-sidekick/internal/flogs"
	"github.com/Danpiel/cr-sidekick/internal/i18n"
	"github.com/Danpiel/cr-sidekick/internal/logformat"
	"github.com/Danpiel/cr-sidekick/internal/store"
	"github.com/Danpiel/cr-sidekick/internal/ui"
	"github.com/Danpiel/cr-sidekick/internal/upload"
)

// Forever Logs (foreverlogs.gg) is where combat logs go unless Chronicle is chosen. The engine is the same for
// both: the chosen site sets every folder's upload address, the engine's token and the names in its messages.

// uploadTarget is the site logs go to: Forever Logs unless Chronicle was chosen.
func uploadTarget(st store.State) string {
	if st.UploadTarget == ui.TargetChronicle {
		return ui.TargetChronicle
	}
	return ui.TargetForeverLogs
}

func (a *app) target() string { return uploadTarget(a.store.Get()) }

// serviceName names the chosen site in the engine's messages.
func (a *app) serviceName() string {
	if a.target() == ui.TargetForeverLogs {
		return flogs.Name
	}
	return "Chronicle"
}

// engineToken is the engine's token: "" while the chosen site has no sign-in. For Forever Logs it is a marker that
// changes with each sign-in; the access tokens themselves are fetched per upload.
func (a *app) engineToken() string {
	if a.target() == ui.TargetForeverLogs {
		if a.flogs == nil {
			return ""
		}
		return a.flogs.Marker()
	}
	return a.cachedToken()
}

func newForeverLogsSession() *flogs.Session {
	return &flogs.Session{
		Client: &flogs.Client{Version: version},
		Keychain: flogs.Keychain{
			Load: store.LoadForeverLogsCredentials, Save: store.SaveForeverLogsCredentials,
			Delete: store.DeleteForeverLogsCredentials,
		},
	}
}

// errNotForever is the answer for a log of another client: Forever Logs takes WoW Forever logs only.
var errNotForever = &upload.Error{Status: http.StatusUnprocessableEntity, Message: "Forever Logs only takes WoW Forever combat logs."}

// uploadForeverLogs sends one archived log to Forever Logs as a new report.
func (a *app) uploadForeverLogs(ctx context.Context, req engine.UploadRequest) (upload.Result, error) {
	if a.logFormatForPath(req.Path) != logformat.LogFormatV22Cleu {
		return upload.Result{}, errNotForever
	}
	st := a.store.Get()
	guildID, guildName := foreverLogsGuild(st)
	source := req.Source
	if source == "" {
		source = req.Path
	}
	// A log that went live is on the site already: its live report is the report, not a second upload.
	if a.live != nil && req.Source != "" {
		if url, ok := a.live.Covered(ctx, req.Source, req.Size); ok {
			a.logger.Info("live report has the log, not uploading it again", "file", req.Source, "url", url)
			return upload.Result{ReportURL: url}, nil
		}
	}
	name := filepath.Base(source)
	if !strings.EqualFold(filepath.Ext(name), ".txt") {
		name = "WoWCombatLog.txt"
	}
	start, ok := logStartTime(name)
	if !ok {
		start = time.Now()
	}
	res, err := a.flogs.Upload(ctx, flogs.Upload{
		Path: req.Path, Size: req.Size, Name: name, Title: reportTitle(guildName, start),
		GuildID: guildID, Fast: req.Fast,
	})
	if err != nil {
		return upload.Result{}, uploadError(err)
	}
	a.logger.Info("forever logs report", "id", res.ReportID, "guild", guildID)
	return upload.Result{ReportURL: res.ReportURL}, nil
}

// uploadError turns a Forever Logs failure into the upload package's errors, which the engine knows how to retry.
func uploadError(err error) error {
	var siteErr *flogs.Error
	var tooLarge *flogs.TooLargeError
	switch {
	case errors.Is(err, flogs.ErrUnauthorized):
		return upload.ErrUnauthorized
	case errors.As(err, &siteErr):
		return &upload.Error{Status: siteErr.Status, Message: siteErr.Message}
	case errors.As(err, &tooLarge):
		return &upload.Error{Status: http.StatusRequestEntityTooLarge, Message: tooLarge.Error()}
	}
	return err
}

// foreverLogsGuild is the guild reports are filed under: the one chosen, else the account's only guild.
func foreverLogsGuild(st store.State) (int64, string) {
	if st.ForeverLogsGuildSet {
		for _, g := range st.ForeverLogsGuilds {
			if g.ID == st.ForeverLogsGuildID {
				return g.ID, g.Name
			}
		}
		return 0, ""
	}
	if len(st.ForeverLogsGuilds) == 1 {
		return st.ForeverLogsGuilds[0].ID, st.ForeverLogsGuilds[0].Name
	}
	return 0, ""
}

// clientLogName is the name WoW gives a combat log: WoWCombatLog-MMDDYY_HHMMSS.txt.
var clientLogName = regexp.MustCompile(`^WoWCombatLog-(\d{6}_\d{6})\.txt$`)

// logStartTime reads when a combat log was started from its name.
func logStartTime(name string) (time.Time, bool) {
	m := clientLogName.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("010206_150405", m[1], time.Local)
	return t, err == nil
}

// reportTitle names a report after its guild (or the game) and when the log was started.
func reportTitle(guild string, start time.Time) string {
	if guild == "" {
		guild = "WoW Forever"
	}
	return guild + " " + start.Format("2006-01-02 15:04")
}

// connectForeverLogs runs the browser sign-in to Forever Logs.
func (a *app) connectForeverLogs(ctx context.Context) {
	signCtx, cancel := context.WithCancel(ctx)
	a.mu.Lock()
	if a.flogsPairing {
		a.mu.Unlock()
		cancel()
		return
	}
	a.flogsPairing = true
	a.flogsCancel = cancel
	a.flogsMsg = ""
	a.mu.Unlock()
	a.render()

	creds, err := a.flogs.SignIn(signCtx, openURL)
	cancel()
	msg := ""
	switch {
	case err == nil:
		a.logger.Info("signed in to forever logs", "user", creds.Username)
		if a.store.Get().AutoUploadOn {
			a.notify(flogs.Name, "Signed in to Forever Logs. Your logs will upload automatically.")
		} else {
			a.notify(flogs.Name, "Signed in to Forever Logs. Switch on automatic upload in Sidekick to send your logs.")
		}
	case errors.Is(err, context.Canceled):
		msg = "Sign-in canceled"
	case errors.Is(err, flogs.ErrDenied):
		msg = "Sign-in refused on Forever Logs"
	default:
		a.logger.Error("forever logs sign-in", "err", err)
		msg = "Couldn't reach Forever Logs, try again"
	}
	a.mu.Lock()
	a.flogsPairing = false
	a.flogsCancel = nil
	a.flogsMsg = msg
	a.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if err == nil {
		a.refreshForeverLogsGuilds(ctx)
	}
	a.engine.TokenChanged()
	a.render()
}

func (a *app) cancelForeverLogs() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.flogsCancel != nil {
		a.flogsCancel()
	}
}

func (a *app) disconnectForeverLogs(ctx context.Context) {
	if err := a.flogs.SignOut(ctx); err != nil {
		a.logger.Error("forget forever logs sign-in", "err", err)
		a.notify(flogs.Name, "Couldn't remove the sign-in from your keychain.")
	}
	if err := a.store.Update(func(s *store.State) { s.ForeverLogsGuilds = nil }); err != nil {
		a.logger.Warn("save forever logs guilds", "err", err)
	}
	a.mu.Lock()
	a.flogsMsg = ""
	a.mu.Unlock()
	a.engine.TokenChanged()
}

// refreshForeverLogsGuilds reads the account's guilds for the guild choice.
func (a *app) refreshForeverLogsGuilds(ctx context.Context) {
	if a.flogs == nil {
		return
	}
	if _, ok, _ := a.flogs.Account(); !ok {
		return
	}
	guilds, err := a.flogs.Guilds(ctx)
	if err != nil {
		a.logger.Warn("read forever logs guilds", "err", err)
		if errors.Is(err, flogs.ErrUnauthorized) {
			a.engine.TokenChanged()
		}
		return
	}
	list := make([]store.ForeverLogsGuild, 0, len(guilds))
	for _, g := range guilds {
		if g.ID > 0 {
			list = append(list, store.ForeverLogsGuild{ID: g.ID, Name: g.Name})
		}
	}
	if err := a.store.Update(func(s *store.State) { s.ForeverLogsGuilds = list }); err != nil {
		a.logger.Warn("save forever logs guilds", "err", err)
	}
	a.refreshUI()
}

// foreverLogsState is the Forever Logs half of the window's site card.
func (a *app) foreverLogsState(l string, st store.State, c *ui.Chronicle) {
	a.mu.Lock()
	c.Pairing, c.Message = a.flogsPairing, a.flogsMsg
	a.mu.Unlock()
	c.Code = ""
	c.Site = hostOf(flogs.BaseURL)
	if a.flogs == nil {
		return
	}
	creds, ok, err := a.flogs.Account()
	if err != nil {
		a.logger.Warn("read forever logs sign-in", "err", err)
	}
	c.Connected = ok && !c.Pairing
	c.User = creds.Username
	if !c.Connected {
		return
	}
	id, _ := foreverLogsGuild(st)
	c.Guild = strconv.FormatInt(id, 10)
	if len(st.ForeverLogsGuilds) > 0 {
		c.Guilds = append(c.Guilds, ui.Option{Value: "0", Label: i18n.T(l, "flogs.personal")})
		for _, g := range st.ForeverLogsGuilds {
			c.Guilds = append(c.Guilds, ui.Option{Value: strconv.FormatInt(g.ID, 10), Label: g.Name})
		}
	}
}

// setForeverLogsGuild files later reports under the guild with this id ("0": a personal log).
func (a *app) setForeverLogsGuild(id string) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n < 0 {
		return
	}
	if err := a.store.Update(func(s *store.State) {
		s.ForeverLogsGuildID, s.ForeverLogsGuildSet = n, true
	}); err != nil {
		a.logger.Error("save forever logs guild", "err", err)
	}
	a.refreshUI()
}

// setTarget switches where logs go.
func (a *app) setTarget(target string) {
	if target != ui.TargetForeverLogs && target != ui.TargetChronicle {
		return
	}
	if err := a.store.Update(func(s *store.State) { s.UploadTarget = target }); err != nil {
		a.logger.Error("save upload target", "err", err)
		return
	}
	a.logger.Info("upload target", "target", target)
	a.engine.TokenChanged()
	a.render()
	if target == ui.TargetForeverLogs {
		go a.refreshForeverLogsGuilds(a.ctx)
	}
}

func targetOptions(l string) []ui.Option {
	return []ui.Option{
		{Value: ui.TargetForeverLogs, Label: i18n.T(l, "target.foreverlogs")},
		{Value: ui.TargetChronicle, Label: i18n.T(l, "target.chronicle")},
	}
}
