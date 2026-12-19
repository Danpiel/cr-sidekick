//go:build !windows

package archon

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
)

// exeCandidates: outside Windows the app has no fixed place; EnvExe names it.
func exeCandidates() []string {
	if runtime.GOOS == "darwin" {
		return []string{"/Applications/Archon App.app/Contents/MacOS/Archon App"}
	}
	return nil
}

// LogDirs are the folders the app may write its log files to.
func LogDirs() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	if runtime.GOOS == "darwin" {
		return []string{filepath.Join(home, "Library", "Logs", "Archon App")}
	}
	return []string{filepath.Join(home, ".config", "Archon App", "logs"), filepath.Join(home, ".config", "archon", "logs")}
}

// Stop asks the app's processes to close, or ends them when force is set.
func Stop(pids []int32, force bool) {
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	for _, pid := range pids {
		if p, err := os.FindProcess(int(pid)); err == nil {
			_ = p.Signal(sig)
		}
	}
}
