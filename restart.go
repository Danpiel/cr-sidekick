package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func hasArg(args []string, wanted string) bool {
	for _, arg := range args {
		if arg == wanted {
			return true
		}
	}
	return false
}

// restartArgs are the arguments of the restarted Sidekick: it waits for this one to exit and starts in the tray, or
// with its window when that was open, so an update does not make the window vanish.
func restartArgs(args []string, window bool) []string {
	required := []string{"--background", "--wait-for-instance"}
	if window {
		required = required[1:]
	}
	var result []string
	for _, arg := range args {
		if window && strings.TrimLeft(arg, "-") == "background" {
			continue
		}
		result = append(result, arg)
	}
	for _, required := range required {
		if !hasArg(result, required) {
			result = append(result, required)
		}
	}
	return result
}

func restartCommand(executable string, args []string) *exec.Cmd {
	cmd := exec.Command(executable, args...)
	cmd.Env = os.Environ()
	return cmd
}

// restartSidekick starts the newly installed executable. The caller should
// cancel the current app only after this succeeds.
func restartSidekick(window bool) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate updated Sidekick: %w", err)
	}
	cmd := restartCommand(executable, restartArgs(os.Args[1:], window))
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start updated Sidekick: %w", err)
	}
	return nil
}
