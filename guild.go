package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/addon"
	"github.com/Danpiel/cr-sidekick/internal/crloot"
	"github.com/Danpiel/cr-sidekick/internal/i18n"
	"github.com/Danpiel/cr-sidekick/internal/logformat"
	"github.com/Danpiel/cr-sidekick/internal/store"
	"github.com/Danpiel/cr-sidekick/internal/ui"
)

// The guild sync: Sidekick is the bridge between the guild site and the guild addon (crloot), and installs the
// addon into WoW Forever folders.

// lootInstallDirs lists the configured WoW Forever folders, where the guild
// sync writes LootSync.lua and reads the addon's SavedVariables.
func (a *app) lootInstallDirs() []string {
	overrides := a.store.Get().WoWLogFormats
	var dirs []string
	for _, install := range a.installs() {
		if logFormatForInstall(install, overrides) == logformat.LogFormatV22Cleu {
			dirs = append(dirs, install.Dir)
		}
	}
	return dirs
}

// lootFeatures are the guild sync's switches as this computer has them.
func (a *app) lootFeatures() crloot.Features {
	off := a.store.Get().CRFeaturesOff
	return crloot.Features{
		Loot:     !slices.Contains(off, crloot.FeatureLoot),
		Roster:   !slices.Contains(off, crloot.FeatureRoster),
		Bank:     !slices.Contains(off, crloot.FeatureBank),
		Calendar: !slices.Contains(off, crloot.FeatureCalendar),
		Events:   !slices.Contains(off, crloot.FeatureEvents),
		GameData: !slices.Contains(off, crloot.FeatureGameData),
	}
}

// onLootStatus is crloot's status callback.
func (a *app) onLootStatus(s crloot.Status) {
	a.refreshUI()
	if s.State == crloot.StatePairing {
		return
	}
	a.mu.Lock()
	retry := a.updateDeferred && !engineBusy(a.status.State)
	a.mu.Unlock()
	if retry {
		go a.autoInstallUpdate() // an automatic update waited for the sign-in to end
	}
}

// lootNotice shows one of crloot's notifications in the interface language.
func (a *app) lootNotice(n crloot.Notice) {
	l := a.language()
	var msg string
	switch n.Kind {
	case crloot.NoticeConnected:
		msg = i18n.T(l, "notice.connected.anon")
		if n.Detail != "" {
			msg = i18n.T(l, "notice.connected", n.Detail)
		}
	case crloot.NoticeAwardsUploaded:
		msg = capitalize(i18n.N(l, n.Count, "note.awards_uploaded")) + "."
	case crloot.NoticeAwardsRejected:
		msg = i18n.T(l, "notice.awards_rejected", n.Count)
		if n.Detail != "" {
			msg += " " + n.Detail
		}
	case crloot.NoticeRaidEditsRejected:
		msg = i18n.T(l, "notice.raid_edits_rejected", n.Count)
		if n.Detail != "" {
			msg += " " + n.Detail
		}
	case crloot.NoticeSignupsRejected:
		msg = i18n.T(l, "notice.signups_rejected", n.Count)
		if n.Detail != "" {
			msg += " " + n.Detail
		}
	case crloot.NoticeKillsRejected:
		msg = i18n.T(l, "notice.kills_rejected", n.Count)
		if n.Detail != "" {
			msg += " " + n.Detail
		}
	default:
		msg = i18n.T(l, "notice."+n.Kind)
		if strings.Contains(msg, "%s") {
			msg = fmt.Sprintf(msg, n.Detail)
		}
	}
	notify(i18n.T(l, "notice.title"), msg)
	a.refreshUI()
}

func capitalize(s string) string {
	for i, r := range s {
		return strings.ToUpper(string(r)) + s[i+len(string(r)):]
	}
	return s
}

func (a *app) guildState(st store.State) ui.Guild {
	g := ui.Guild{Server: hostOf(crloot.DefaultServer), AddonAuto: !st.AddonAutoUpdateOff}
	a.addonMu.Lock()
	g.AddonLatest = a.addonRelease.Version
	g.AddonChecking = a.addonChecking
	a.addonMu.Unlock()
	if a.loot == nil {
		return g
	}
	ls := a.loot.Status()
	g.Server = a.loot.Host()
	g.Name = ls.Name
	if ls.Guild != "" && ls.Name != "" {
		g.Name = ls.Name + " · " + ls.Guild
	}
	g.Code = ls.Code
	g.LastSync = ls.LastSync
	g.Member = ls.Member
	g.Err = ls.Message
	switch ls.State {
	case crloot.StatePairing:
		g.Conn = ui.GuildPairing
	case crloot.StateConnected:
		g.Conn = ui.GuildConnected
	case crloot.StateNotOfficer:
		g.Conn = ui.GuildNotOfficer
	case crloot.StateError:
		g.Conn = ui.GuildError
	default:
		g.Conn = ui.GuildDisconnected
	}
	for _, name := range crloot.FeatureNames {
		fs := ls.Feature[name]
		g.Features = append(g.Features, ui.Feature{
			Key: name, On: !slices.Contains(st.CRFeaturesOff, name),
			At: fs.At, Count: fs.Count, Note: fs.Note, Err: fs.Err,
		})
	}
	return g
}

func (a *app) ConnectGuild() {
	if a.loot != nil {
		a.loot.Connect(a.ctx, openURL)
	}
}

func (a *app) CancelGuild() {
	if a.loot != nil {
		a.loot.CancelConnect()
	}
}

func (a *app) DisconnectGuild() {
	if a.loot != nil {
		a.loot.Disconnect(a.ctx)
	}
}

func (a *app) SyncGuild() {
	if a.loot != nil {
		a.loot.SyncNow()
	}
}

func (a *app) SetFeature(key string, on bool) {
	if !slices.Contains(crloot.FeatureNames, key) {
		return
	}
	err := a.store.Update(func(s *store.State) {
		s.CRFeaturesOff = slices.DeleteFunc(s.CRFeaturesOff, func(k string) bool { return k == key })
		if !on {
			s.CRFeaturesOff = append(s.CRFeaturesOff, key)
		}
	})
	if err != nil {
		a.logger.Error("save guild sync feature", "feature", key, "err", err)
	}
	a.logger.Info("guild sync feature", "feature", key, "on", on)
	a.refreshUI()
	// The next pass writes the switches into LootSync.lua, so the addon stops (or starts) collecting.
	a.SyncGuild()
}

// ---- The guild addon ---------------------------------------------------------------------------------------------

var addonHTTP = &http.Client{Timeout: 5 * time.Minute}

// checkAddon looks for the newest addon release at launch. After that the guild site tells of a new one
// (releasesignal.go): no check on a timer.
func (a *app) checkAddon(ctx context.Context) {
	a.checkAddonOnce(ctx)
}

func (a *app) checkAddonOnce(ctx context.Context) {
	a.addonMu.Lock()
	a.addonChecking = true
	a.addonMu.Unlock()
	a.refreshUI()
	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	rel, err := addon.Latest(cctx, addonHTTP)
	cancel()
	a.addonMu.Lock()
	a.addonChecking = false
	if err == nil {
		a.addonRelease = rel
	}
	a.addonMu.Unlock()
	if err != nil {
		a.logger.Warn("guild addon release check", "err", err)
	} else {
		a.logger.Info("guild addon release", "version", rel.Version)
	}
	a.refreshUI()
	if err == nil {
		a.autoUpdateAddon()
	}
}

// gameIsRunning reports whether the engine last saw a game running.
func (a *app) gameIsRunning() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return gameRunning(a.status.State)
}

// autoUpdateAddon is the guild addon's automatic update. It runs when a release check ends, at launch once the
// engine has looked for the game, and when the game closes. With the game closed it first carries the old addon's
// saved data over to the renamed addon (migrateAddonData). Then, unless the switch is off, it updates every WoW
// Forever folder whose addon is older than the newest release, as addon.Package.PlanFor decides: with the game closed
// right away; with the game running right away when the next /reload loads the new version whole, and otherwise the
// release is staged (downloaded and checked, kept in memory) and installed when the game closes, which calls this
// again. Folders without the addon and development copies are left alone.
func (a *app) autoUpdateAddon() {
	if !a.addonAutoMu.TryLock() {
		return // a pass is under way
	}
	defer a.addonAutoMu.Unlock()
	if a.stateDebug {
		return // the state debug mode's statuses are made up
	}
	a.mu.Lock()
	seen, running := a.statusSeen, gameRunning(a.status.State)
	a.mu.Unlock()
	if !seen {
		return
	}
	dirs := a.lootInstallDirs()
	if !running {
		a.migrateAddonData(dirs)
	}
	if a.store.Get().AddonAutoUpdateOff {
		a.setAddonStaged(nil)
		return
	}
	a.addonMu.Lock()
	rel := a.addonRelease
	a.addonMu.Unlock()
	if rel.ZipURL == "" {
		return // not checked yet: checkAddonOnce calls again
	}
	todo := addonUpdatesFor(dirs, rel)
	if len(todo) == 0 {
		a.setAddonStaged(nil)
		return
	}
	pkg, err := a.addonPackage(rel)
	if err != nil {
		a.logger.Warn("download the guild addon", "version", rel.Version, "err", err)
		return
	}
	a.addonMu.Lock()
	before := a.addonStaged
	a.addonMu.Unlock()
	staged := map[string]string{}
	for _, dir := range todo {
		switch pkg.PlanFor(dir, running) {
		case addon.InstallNow:
			a.logger.Info("updating the guild addon by itself", "dir", dir, "to", rel.Version, "game_running", running)
			if err := a.installAddon(dir, pkg, true); err != nil && running {
				staged[dir] = rel.Version // the game may hold a file: try again once it has closed
			}
		case addon.InstallAtExit:
			if before[dir] != rel.Version {
				a.logger.Info("the guild addon waits for the game to close: it needs a restart to load", "dir", dir, "to", rel.Version)
			}
			staged[dir] = rel.Version
		}
	}
	a.setAddonStaged(staged)
	a.kickReleaseReport() // the site hears what is installed or waits now
}

// addonUpdatesFor lists the folders of dirs whose guild addon is older than rel: not those without the addon, nor
// development copies.
func addonUpdatesFor(dirs []string, rel addon.Release) []string {
	var out []string
	for _, dir := range dirs {
		if found, ok := addon.Find(dir); ok && !found.Dev && addon.Newer(rel.Version, found.Version) {
			out = append(out, dir)
		}
	}
	return out
}

// addonPackage is rel downloaded and checked. The newest one is kept, for the next folder and for the game's exit.
func (a *app) addonPackage(rel addon.Release) (*addon.Package, error) {
	a.addonPkgMu.Lock()
	defer a.addonPkgMu.Unlock()
	if a.addonPkg != nil && a.addonPkg.Release == rel {
		return a.addonPkg, nil
	}
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Minute)
	defer cancel()
	pkg, err := addon.Download(ctx, addonHTTP, rel)
	if err != nil {
		return nil, err
	}
	a.addonPkg = pkg
	return pkg, nil
}

// setAddonStaged records the folders whose update waits for the game to close, with the version that waits.
func (a *app) setAddonStaged(staged map[string]string) {
	a.addonMu.Lock()
	a.addonStaged = staged
	a.addonMu.Unlock()
	a.refreshUI()
}

// migrateAddonData copies, in each WoW Forever folder that has the renamed addon, the old addon's SavedVariables to
// the new file name (addon.MigrateSavedVariables). Only while the game is closed, as the game writes them when it
// quits.
func (a *app) migrateAddonData(dirs []string) {
	for _, dir := range dirs {
		wrote, err := addon.MigrateSavedVariables(dir)
		if err != nil {
			a.logger.Warn("copy the guild addon's saved data to its new name", "dir", dir, "err", err)
		}
		if len(wrote) > 0 {
			a.logger.Info("copied the guild addon's saved data to its new name", "dir", dir, "files", wrote)
		}
	}
}

// SetAddonAuto switches the guild addon's automatic updates on this computer.
func (a *app) SetAddonAuto(on bool) {
	if err := a.store.Update(func(s *store.State) { s.AddonAutoUpdateOff = !on }); err != nil {
		a.logger.Error("save addon auto update", "err", err)
	}
	a.logger.Info("guild addon auto update", "on", on)
	a.kickReleaseReport()
	if !on {
		a.setAddonStaged(nil)
	}
	a.refreshUI()
	if on {
		go a.autoUpdateAddon()
	}
}

// addonState is the guild addon in one WoW Forever folder, for the window.
func (a *app) addonState(installDir string) ui.Addon {
	var s ui.Addon
	if found, ok := addon.Find(installDir); ok {
		s.Installed, s.Version, s.Dev = true, found.Version, found.Dev
	}
	a.addonMu.Lock()
	s.Busy = a.addonBusy[installDir]
	s.Staged = a.addonStaged[installDir]
	if key := a.addonErr[installDir]; key != "" {
		s.Err = a.t(key)
	}
	a.addonMu.Unlock()
	return s
}

// InstallAddon installs or updates the guild addon in a WoW Forever folder, keeping the replaced version as a
// backup in Interface/ChronicleSidekick-Backup.
func (a *app) InstallAddon(installDir string) { _ = a.installAddon(installDir, nil, false) }

// installAddon installs pkg in a WoW Forever folder; a nil pkg is the newest release, fetched when not known yet.
// auto marks an update Sidekick started by itself: its failure shows in the window and the log but pops up no
// notification (it would every few hours while the cause lasts), and with the game running not even in the window,
// as autoUpdateAddon tries again once the game has closed.
func (a *app) installAddon(installDir string, pkg *addon.Package, auto bool) error {
	a.addonMu.Lock()
	if a.addonBusy == nil {
		a.addonBusy, a.addonErr = map[string]bool{}, map[string]string{}
	}
	if a.addonBusy[installDir] {
		a.addonMu.Unlock()
		return errors.New("an install in this folder is under way")
	}
	a.addonBusy[installDir] = true
	delete(a.addonErr, installDir)
	rel := a.addonRelease
	a.addonMu.Unlock()
	a.refreshUI()

	running := a.gameIsRunning()
	var err error
	if pkg == nil {
		if rel.ZipURL == "" {
			cctx, cancel := context.WithTimeout(a.ctx, time.Minute)
			rel, err = addon.Latest(cctx, addonHTTP)
			cancel()
		}
		if err == nil {
			pkg, err = a.addonPackage(rel)
		}
	}
	reload := false
	if err == nil {
		reload = pkg.Reloadable(installDir)
		err = pkg.Install(installDir)
	}

	a.addonMu.Lock()
	delete(a.addonBusy, installDir)
	switch {
	case err == nil:
		a.addonRelease = pkg.Release
		delete(a.addonStaged, installDir)
	case !auto || !running:
		a.addonErr[installDir] = addonErrKey(err)
	}
	a.addonMu.Unlock()
	if err != nil {
		a.logger.Error("install guild addon", "dir", installDir, "auto", auto, "game_running", running, "err", err)
		if !auto {
			a.notify("CR Sidekick", a.t("dialog.addonFailed", a.t(addonErrKey(err))))
		}
		a.refreshUI()
		return err
	}
	a.logger.Info("installed guild addon", "dir", installDir, "version", pkg.Release.Version, "game_running", running,
		"reload", running && reload)
	done := "dialog.addonDoneNext"
	switch {
	case running && reload:
		done = "dialog.addonDone"
	case running:
		done = "dialog.addonDoneRestart"
	default:
		a.migrateAddonData([]string{installDir})
	}
	a.notify("CR Sidekick", a.t(done, pkg.Release.Version, installDir))
	// The install replaced the addon folder; write LootSync.lua into the new one.
	a.SyncGuild()
	a.refreshUI()
	a.kickReleaseReport() // the guild site hears the new version: its confirmation
	return nil
}

func addonErrKey(err error) string {
	switch {
	case errors.Is(err, addon.ErrDevFolder):
		return "addon.errDev"
	case errors.Is(err, addon.ErrNoZip):
		return "addon.errNoZip"
	case errors.Is(err, addon.ErrBadZip):
		return "addon.errBadZip"
	case errors.Is(err, addon.ErrTooLarge):
		return "addon.errTooLarge"
	}
	return "addon.errOther"
}
