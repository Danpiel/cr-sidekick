// Package legacy knows the names CR Sidekick had as Chronicle Sidekick (until 0.39.0) and moves what it left under
// them to the present ones. Every move can be cut short and done again: what stays behind is moved at the next start.
package legacy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DataDir is the folder of the settings in the user's configuration folder.
	DataDir    = "cr-sidekick"
	OldDataDir = "chronicle-sidekick"
	// ArchiveDir, in a WoW folder, holds the copies of combat logs waiting for their upload.
	ArchiveDir    = "CRSidekick"
	oldArchiveDir = "ChronicleSidekick"
	// BackupDir, in a WoW folder's Interface, holds the replaced versions of the guild addon.
	BackupDir    = "CRSidekick-Backup"
	oldBackupDir = "ChronicleSidekick-Backup"
	// Executable is the program's name without the extension.
	Executable    = "cr-sidekick"
	OldExecutable = "chronicle-sidekick"
)

// MoveTree moves from to to. Where to exists already, or from does not move as a whole (a program holds a file in it),
// it moves what it can, file by file; a file to already has stays in from. A from that is not there is no error.
func MoveTree(from, to string) error {
	fi, err := os.Lstat(from)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = os.Lstat(to)
	if errors.Is(err, os.ErrNotExist) {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		if !fi.IsDir() {
			return err
		}
		if err := os.Mkdir(to, fi.Mode().Perm()); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if target, err := os.Lstat(to); err != nil {
		return err
	} else if !fi.IsDir() || !target.IsDir() {
		return &os.PathError{Op: "move", Path: from, Err: os.ErrExist}
	}
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		errs = append(errs, MoveTree(filepath.Join(from, entry.Name()), filepath.Join(to, entry.Name())))
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return os.Remove(from)
}

// MoveArchives moves the archived logs of the WoW folder install to ArchiveDir. The paths saved elsewhere follow with
// ArchivePath.
func MoveArchives(install string) error {
	return MoveTree(filepath.Join(install, oldArchiveDir), filepath.Join(install, ArchiveDir))
}

// MoveBackups moves the addon backups of the WoW folder install to BackupDir.
func MoveBackups(install string) error {
	iface := filepath.Join(install, "Interface")
	return MoveTree(filepath.Join(iface, oldBackupDir), filepath.Join(iface, BackupDir))
}

// ArchiveInstall is the WoW folder of a path inside its archive folder under either name; ok is false for any other
// path.
func ArchiveInstall(path string) (install string, ok bool) {
	install, _, _, ok = splitArchive(path)
	return install, ok
}

// ArchivePath is where the archived file path is now: under the name it has when it is there, else under the other
// one when it is there. A file that is under neither gets the present name. A path outside an archive is returned as
// it is.
func ArchivePath(path string) string {
	install, name, rest, ok := splitArchive(path)
	if !ok || exists(path) {
		return path
	}
	present := filepath.Join(install, ArchiveDir, rest)
	if name == ArchiveDir {
		if old := filepath.Join(install, oldArchiveDir, rest); exists(old) {
			return old
		}
	}
	return present
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func splitArchive(path string) (install, name, rest string, ok bool) {
	rest = ""
	for dir := path; ; {
		parent, base := filepath.Dir(dir), filepath.Base(dir)
		if parent == dir {
			return "", "", "", false
		}
		if rest != "" && (strings.EqualFold(base, ArchiveDir) || strings.EqualFold(base, oldArchiveDir)) {
			name = ArchiveDir
			if strings.EqualFold(base, oldArchiveDir) {
				name = oldArchiveDir
			}
			return parent, name, rest, true
		}
		rest = filepath.Join(base, rest)
		dir = parent
	}
}
