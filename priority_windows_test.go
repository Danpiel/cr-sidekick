package main

import (
	"testing"

	"golang.org/x/sys/windows"
)

// An open window needs a normal priority, or Windows calls it hung whenever the processor is busy.
func TestPriorityFollowsTheWindow(t *testing.T) {
	self := windows.CurrentProcess()
	before, err := windows.GetPriorityClass(self)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.SetPriorityClass(self, before) })

	if err := lowerPriority(); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		open bool
		want uint32
	}{
		{true, windows.NORMAL_PRIORITY_CLASS},
		{false, windows.BELOW_NORMAL_PRIORITY_CLASS},
		{true, windows.NORMAL_PRIORITY_CLASS},
	} {
		if err := priorityForWindow(step.open); err != nil {
			t.Fatal(err)
		}
		if got, err := windows.GetPriorityClass(self); err != nil || got != step.want {
			t.Errorf("window open %v: priority class %#x (%v), want %#x", step.open, got, err, step.want)
		}
	}
}
