package archon

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/windows/registry"
)

// exeCandidates are the places the installer may have put the app: its usual folders, then what the uninstall
// entries say.
func exeCandidates() []string {
	var out []string
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		for _, dir := range []string{"Archon App", "archon", "archon-app"} {
			out = append(out, filepath.Join(local, "Programs", dir, ProcessName))
		}
	}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		if root := os.Getenv(env); root != "" {
			out = append(out, filepath.Join(root, "Archon App", ProcessName))
		}
	}
	return append(out, uninstallEntries()...)
}

const uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall`

func uninstallEntries() []string {
	var out []string
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		k, err := registry.OpenKey(root, uninstallKey, registry.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		names, _ := k.ReadSubKeyNames(-1)
		k.Close()
		for _, name := range names {
			sub, err := registry.OpenKey(root, uninstallKey+`\`+name, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			display, _, _ := sub.GetStringValue("DisplayName")
			location, _, _ := sub.GetStringValue("InstallLocation")
			sub.Close()
			if strings.HasPrefix(display, "Archon App") && location != "" {
				out = append(out, filepath.Join(location, ProcessName))
			}
		}
	}
	return out
}

// LogDirs are the folders the app may write its log files to.
func LogDirs() []string {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return nil
	}
	return []string{filepath.Join(appData, "Archon App", "logs"), filepath.Join(appData, "archon", "logs")}
}

// Stop asks the app's processes to close, or ends them when force is set. Asking is a window close, which lets
// the app finish its report; an app that only hides to its tray stays, and the caller then forces it.
func Stop(pids []int32, force bool) {
	if len(pids) == 0 {
		return
	}
	args := []string{}
	if force {
		args = append(args, "/F", "/T")
	}
	for _, pid := range pids {
		args = append(args, "/PID", strconv.Itoa(int(pid)))
	}
	cmd := exec.Command("taskkill", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
}
