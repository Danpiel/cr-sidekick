package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows/registry"

	"github.com/Danpiel/cr-sidekick/internal/store"
	"github.com/Danpiel/cr-sidekick/internal/update"
)

// oldInstallKey is where the setup before 0.39.0 kept its folder; the present one removes it.
const oldInstallKey = `Software\Chronicle Sidekick`

func oldInstallDir() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, oldInstallKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	dir, _, _ := k.GetStringValue("InstallDir")
	return dir
}

// renameProgram gives an installed chronicle-sidekick.exe its present name. The in-app updater only replaces the
// executable, so the first start of 0.39.0 or later after it runs the setup of its own version, silently: the setup
// knows the shortcuts, the entry in Apps and the uninstaller too. It asks this Sidekick to quit and starts the
// renamed one. A failed download is tried again at the next start, a setup that ran and failed with the next version.
func (a *app) renameProgram(ctx context.Context) {
	dir := filepath.Join(a.dataDir, setupDir)
	removeSetup(ctx, dir)
	exe, err := os.Executable()
	if err != nil || version == "" || version == "dev" || !oldNamedInstall(exe, oldInstallDir()) ||
		a.store.Get().SetupVersion == version {
		return
	}
	downloadCtx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()
	setup, err := update.DownloadSetup(downloadCtx, version, dir)
	if err != nil {
		a.logger.Warn("download the setup that renames the program; the next start tries again", "err", err)
		return
	}
	if !a.reserveRestart(ctx, 5*time.Second) {
		return
	}
	defer a.releaseRestart()
	if err := a.store.Update(func(s *store.State) { s.SetupVersion = version }); err != nil {
		a.logger.Warn("save the setup's version", "err", err)
		return
	}
	a.logger.Info("running the setup to rename the program", "from", exe)
	cmd := exec.Command(setup, "/S", "/RELAUNCH")
	cmd.Dir = dir
	if err := cmd.Run(); err != nil {
		a.logger.Warn("the setup did not rename the program", "err", err)
	}
}
