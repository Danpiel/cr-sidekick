package addon

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// MigrateSavedVariables carries the old addon's saved data over to the renamed one. The game names an addon's
// SavedVariables file after its folder, so ChainReactionCompanion reads ChainReactionCompanion.lua, while the data
// is in ChronicleCompanionForever.lua; the global inside, ChronicleCompanionForeverDB, is the same. In every account
// of installDir that has no ChainReactionCompanion.lua yet, it copies ChronicleCompanionForever.lua.bak and then
// ChronicleCompanionForever.lua to the new names. An account with the new file is the renamed addon's already and is
// left alone, as is everything while installDir has no ChainReactionCompanion folder: a copy made before it is
// installed would go stale while the old addon keeps saving.
//
// Call it only while the game is closed: the game writes these files as it quits. It returns the files it wrote; an
// account that fails is tried again on the next call.
func MigrateSavedVariables(installDir string) ([]string, error) {
	if InstalledFolder(installDir) != Folder {
		return nil, nil
	}
	accounts := filepath.Join(installDir, "WTF", "Account")
	entries, err := os.ReadDir(accounts)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var wrote []string
	var first error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		saved := filepath.Join(accounts, entry.Name(), "SavedVariables")
		if _, err := os.Lstat(filepath.Join(saved, Folder+".lua")); !errors.Is(err, os.ErrNotExist) {
			continue // the renamed addon's data, or a file that cannot be looked at: never overwritten
		}
		// The .bak first: the .lua is what marks the account done.
		for _, suffix := range []string{".lua.bak", ".lua"} {
			to := filepath.Join(saved, Folder+suffix)
			copied, err := copyIfMissing(filepath.Join(saved, OldFolder+suffix), to)
			if err != nil {
				if first == nil {
					first = err
				}
				break
			}
			if copied {
				wrote = append(wrote, to)
			}
		}
	}
	return wrote, first
}

// copyIfMissing copies the regular file from to to, keeping its time, unless from is missing or to exists. The copy
// is written beside to and renamed into place, so to is never half written.
func copyIfMissing(from, to string) (bool, error) {
	info, err := os.Stat(from)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	if _, err := os.Lstat(to); !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	src, err := os.Open(from)
	if err != nil {
		return false, err
	}
	defer func() { _ = src.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(to), "."+filepath.Base(to)+"-*.tmp")
	if err != nil {
		return false, err
	}
	tmpPath := tmp.Name()
	_, err = io.Copy(tmp, src)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chtimes(tmpPath, info.ModTime(), info.ModTime())
	}
	if err == nil {
		err = os.Rename(tmpPath, to)
	}
	if err != nil {
		_ = os.Remove(tmpPath)
		return false, fmt.Errorf("addon: copy %s to %s: %w", from, to, err)
	}
	return true, nil
}
