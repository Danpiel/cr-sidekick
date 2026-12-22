package store

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/legacy"
)

// stateFile is the settings, in Dir.
const stateFile = "state.json"

// Dirs are the directory of Sidekick's files and the one it had until 0.39.0.
func Dirs() (dir, old string, err error) {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return "", "", err
	}
	return filepath.Join(cfg, legacy.DataDir), filepath.Join(cfg, legacy.OldDataDir), nil
}

// Dir is the directory holding Sidekick's files: the old one as long as the settings are only there.
func Dir() (string, error) {
	dir, old, err := Dirs()
	if err != nil {
		return "", err
	}
	return dirInUse(dir, old), nil
}

func dirInUse(dir, old string) string {
	if !hasState(dir) && hasState(old) {
		return old
	}
	return dir
}

func hasState(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, stateFile))
	return err == nil
}

// MigrateDir moves the old directory to the present name and returns the one to use, which exists. Only the Sidekick
// that holds the instance lock may call it. When the directory cannot be moved, Sidekick goes on in the old one, with
// everything in it, and err says why; the next start tries again.
func MigrateDir() (string, error) {
	dir, old, err := Dirs()
	if err != nil {
		return "", err
	}
	return migrateDir(dir, old, moveWait)
}

// moveWait is how long the move of the directory is tried: the Sidekick that just made way for this one may still have
// its crash log open.
const moveWait = 3 * time.Second

func migrateDir(dir, old string, wait time.Duration) (string, error) {
	if dirInUse(dir, old) == dir {
		return dir, os.MkdirAll(dir, 0o700)
	}
	// Without settings the present directory can only be an empty one.
	if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return old, err
	}
	for deadline := time.Now().Add(wait); ; time.Sleep(100 * time.Millisecond) {
		err := os.Rename(old, dir)
		if err == nil {
			return dir, nil
		}
		if time.Now().After(deadline) {
			return old, err
		}
	}
}

// MoveArchives moves the archived logs of the WoW folders the state knows to the present folder name and corrects
// their saved paths. It returns the folders it looked at. A log that cannot be moved keeps its old path.
func (s *Store) MoveArchives() ([]string, error) {
	st := s.Get()
	seen := map[string]bool{}
	var installs []string
	add := func(dir string) {
		if dir != "" && !seen[dir] {
			seen[dir] = true
			installs = append(installs, dir)
		}
	}
	for _, group := range st.ArchiveGroups {
		add(group.InstallDirectory)
		for _, path := range group.paths() {
			if install, ok := legacy.ArchiveInstall(*path); ok {
				add(install)
			}
		}
	}
	for _, request := range st.AddonRequests {
		add(request.InstallDirectory)
	}
	var errs []error
	for _, install := range installs {
		errs = append(errs, legacy.MoveArchives(install))
	}
	changed := false
	for _, group := range st.ArchiveGroups {
		for _, path := range group.paths() {
			changed = changed || legacy.ArchivePath(*path) != *path
		}
	}
	if changed {
		errs = append(errs, s.Update(func(s *State) {
			for id, group := range s.ArchiveGroups {
				for _, path := range group.paths() {
					*path = legacy.ArchivePath(*path)
				}
				s.ArchiveGroups[id] = group
			}
		}))
	}
	return installs, errors.Join(errs...)
}

// paths are the archived files the group names.
func (g *ArchiveGroup) paths() []*string {
	var paths []*string
	for i := range g.Files {
		paths = append(paths, &g.Files[i])
	}
	if g.Snapshot != nil {
		for _, path := range []*string{&g.Snapshot.CombatPath, &g.Snapshot.StoragePath, &g.Snapshot.CollectionsPath} {
			if *path != "" {
				paths = append(paths, path)
			}
		}
	}
	return paths
}
