package main

import "golang.org/x/sys/windows"

// lowerPriority makes the uploader yield to the game.
func lowerPriority() error {
	return windows.SetPriorityClass(windows.CurrentProcess(), windows.BELOW_NORMAL_PRIORITY_CLASS)
}

// priorityForWindow gives Sidekick a normal priority while its window is open, and lowers it again when it closes.
//
// With every core busy at normal priority (the game and a build are enough) Windows runs a thread below normal only
// about every four seconds. A window that takes five seconds to answer is swapped for a "not responding" copy and back
// after each message it does get to, dozens of times in a row: it looks as if Sidekick restarted several times a
// second. The whole process has to go up, not just the window's thread: a frame is drawn by several of Go's threads,
// and any of them left waiting holds the others up.
func priorityForWindow(open bool) error {
	if !open {
		return lowerPriority()
	}
	return windows.SetPriorityClass(windows.CurrentProcess(), windows.NORMAL_PRIORITY_CLASS)
}
