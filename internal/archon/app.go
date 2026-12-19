package archon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Danpiel/cr-sidekick/internal/watch"
)

// EnvExe names the Archon App's executable when it is not where the installer puts it.
const EnvExe = "CR_SIDEKICK_ARCHON"

// Find returns the Archon App's executable, when it is installed.
func Find() (string, bool) {
	candidates := append([]string{os.Getenv(EnvExe)}, exeCandidates()...)
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c, true
		}
	}
	return "", false
}

// isArchon reports whether a process name is the Archon App's.
func isArchon(name string) bool {
	switch strings.ToLower(filepath.Base(name)) {
	case "archon app.exe", "archon app", "archon-app", "archon":
		return true
	}
	return false
}

// Running lists the Archon App's processes; none means it is closed.
func Running(ctx context.Context, procs watch.Procs) ([]int32, error) {
	list, err := procs.List(ctx)
	if err != nil {
		return nil, err
	}
	var pids []int32
	for _, p := range list {
		if isArchon(p.Name) {
			pids = append(pids, p.PID)
		}
	}
	return pids, nil
}

// Start launches the Archon App with args and does not wait for it.
func Start(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
