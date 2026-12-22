package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/legacy"
)

// Sidekick was Chronicle Sidekick, and until 0.39.0 its files kept that name. The settings folder, the archived logs
// that wait for an upload and the login entry move as Sidekick starts; leaveOldNames does the rest in the background.

// leaveOldNames renames what no part of Sidekick waits for: the addon backups in every WoW folder, archives nothing
// refers to and, on Windows, the installed program itself.
func (a *app) leaveOldNames(ctx context.Context) {
	handled := map[string]bool{}
	for _, dir := range a.archiveInstalls {
		handled[canonicalWoWPath(dir)] = true
	}
	for _, install := range a.installs() {
		if err := legacy.MoveBackups(install.Dir); err != nil {
			a.logger.Warn("move the addon backups to the new folder; the next start tries again", "install", install.Dir, "err", err)
		}
		// Where the start could not move a log, the saved paths still name the old folder.
		if handled[canonicalWoWPath(install.Dir)] {
			continue
		}
		if err := legacy.MoveArchives(install.Dir); err != nil {
			a.logger.Warn("move the archived logs to the new folder; the next start tries again", "install", install.Dir, "err", err)
		}
	}
	a.renameProgram(ctx)
}

// setupDir, in the data folder, holds the setup while it renames the program.
const setupDir = "setup"

// oldNamedInstall reports whether exe is the program the setup put into installDir under its old name. A portable
// copy keeps the name its user gave it.
func oldNamedInstall(exe, installDir string) bool {
	return installDir != "" && strings.EqualFold(filepath.Base(exe), legacy.OldExecutable+".exe") &&
		canonicalWoWPath(filepath.Dir(exe)) == canonicalWoWPath(installDir)
}

// removeSetup removes the setup that renamed the program; it may still be ending.
func removeSetup(ctx context.Context, dir string) {
	for range 20 {
		if os.RemoveAll(dir) == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// reserveRestart waits until nothing is under way and the window is closed, then marks Sidekick as updating, which
// keeps everything else from starting. It returns false when ctx ends.
func (a *app) reserveRestart(ctx context.Context, every time.Duration) bool {
	for {
		if !a.guildBusy() && (a.win == nil || !a.win.IsOpen()) {
			a.mu.Lock()
			free := !a.occupied()
			if free {
				a.updating = true
			}
			a.mu.Unlock()
			if free {
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(every):
		}
	}
}

func (a *app) releaseRestart() {
	a.mu.Lock()
	a.updating = false
	a.mu.Unlock()
	a.render()
}
