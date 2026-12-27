package ui

import (
	"image"
	"testing"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/Danpiel/cr-sidekick/internal/i18n"
)

func TestFirstSteps(t *testing.T) {
	u := &UI{act: NoActions{}}
	done := func(s State) (n int) {
		for _, st := range u.setupSteps(s) {
			if st.done {
				n++
			}
		}
		return n
	}
	fresh := State{Lang: i18n.English, Searching: true}
	if got := done(fresh); got != 0 {
		t.Errorf("a fresh install has %d steps done", got)
	}
	if u.setupSteps(fresh)[0].action != nil {
		t.Error("the folder is asked for while Sidekick still looks for it")
	}
	s := State{Lang: i18n.English, Folders: []Folder{{Path: `C:\WoW`, Forever: true}}}
	if got := done(s); got != 1 {
		t.Errorf("with the game found %d steps are done", got)
	}
	if !needsSetup(u.setupSteps(s), false) || needsSetup(u.setupSteps(s), true) {
		t.Error("the steps are shown until they are done or put away")
	}
	s.Guild.Conn, s.Chronicle.Connected, s.Folders[0].Addon.Installed = GuildConnected, true, true
	if steps := u.setupSteps(s); done(s) != 3 || steps[3].action == nil {
		t.Error("signed in to the log site, but nothing asks to switch the upload on")
	}
	s.UploadDeclined = true
	if done(s) != 4 {
		t.Error("the upload was switched off, but the first steps ask for it")
	}
	s.AutoUpload, s.UploadDeclined = true, false
	if steps := u.setupSteps(s); done(s) != len(steps) || needsSetup(steps, false) {
		t.Error("everything is done, but the steps are still shown")
	}
}

// A widget that draws nothing leaves no double gap.
func TestColumnSkipsEmptyWidgets(t *testing.T) {
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(100, 500)}}
	box := func(gtx C) D { return D{Size: image.Pt(30, 20)} }
	nothing := func(gtx C) D { return D{} }
	if got := column(gtx, 10, nothing, box, nil, nothing, box, nothing).Size; got != image.Pt(30, 50) {
		t.Errorf("size = %v, want 30x50", got)
	}
}
