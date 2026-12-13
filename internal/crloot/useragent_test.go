package crloot

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Danpiel/cr-sidekick/internal/addon"
)

// The User-Agent names Sidekick's version and system and the addon's version in the first install that has it, a
// development copy marked; with no addon the addon's product has no version.
func TestUserAgent(t *testing.T) {
	empty, game := t.TempDir(), t.TempDir()
	installs := []string{empty}
	s := New(Config{Version: "0.34.0", Installs: func() []string { return installs }})
	system := " (" + runtime.GOOS + "; " + runtime.GOARCH + ")"
	if got, want := s.userAgent(), "ChronicleSidekick/0.34.0"+system+" ChainReactionCompanion/"; got != want {
		t.Errorf("no addon: %q, want %q", got, want)
	}

	dir := addon.Dir(game)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	toc := "## Title: Chain Reaction Companion\n## Version: 1.13.0\n"
	if err := os.WriteFile(filepath.Join(dir, addon.Folder+".toc"), []byte(toc), 0o644); err != nil {
		t.Fatal(err)
	}
	installs = []string{empty, game}
	if got, want := s.userAgent(), "ChronicleSidekick/0.34.0"+system+" ChainReactionCompanion/1.13.0"; got != want {
		t.Errorf("the addon: %q, want %q", got, want)
	}
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := s.userAgent(), "ChronicleSidekick/0.34.0"+system+" ChainReactionCompanion/1.13.0 (dev)"; got != want {
		t.Errorf("a git checkout: %q, want %q", got, want)
	}
	if got, want := New(Config{}).userAgent(), "ChronicleSidekick"+system+" ChainReactionCompanion/"; got != want {
		t.Errorf("a development build: %q, want %q", got, want)
	}
}
