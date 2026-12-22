package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

func put(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

func TestMigrateDir(t *testing.T) {
	t.Parallel()
	t.Run("a fresh install", func(t *testing.T) {
		cfg := t.TempDir()
		dir, old := filepath.Join(cfg, "cr-sidekick"), filepath.Join(cfg, "chronicle-sidekick")
		got, err := migrateDir(dir, old, 0)
		require.NoError(t, err)
		require.Equal(t, dir, got)
		require.DirExists(t, dir)
		require.NoDirExists(t, old)
	})
	t.Run("the old folder moves with everything in it", func(t *testing.T) {
		cfg := t.TempDir()
		dir, old := filepath.Join(cfg, "cr-sidekick"), filepath.Join(cfg, "chronicle-sidekick")
		put(t, filepath.Join(old, stateFile), `{"installation_id":"x"}`)
		put(t, filepath.Join(old, "wcl.json"), "{}")
		require.NoError(t, os.Mkdir(dir, 0o700))
		require.Equal(t, old, dirInUse(dir, old), "until it has moved")
		got, err := migrateDir(dir, old, 0)
		require.NoError(t, err)
		require.Equal(t, dir, got)
		require.Equal(t, dir, dirInUse(dir, old))
		require.FileExists(t, filepath.Join(dir, "wcl.json"))
		require.NoDirExists(t, old)
		st, err := Open(filepath.Join(dir, stateFile))
		require.NoError(t, err)
		require.Equal(t, "x", st.Get().InstallationID)
	})
	t.Run("the present settings win", func(t *testing.T) {
		cfg := t.TempDir()
		dir, old := filepath.Join(cfg, "cr-sidekick"), filepath.Join(cfg, "chronicle-sidekick")
		put(t, filepath.Join(old, stateFile), "{}")
		put(t, filepath.Join(dir, stateFile), "{}")
		got, err := migrateDir(dir, old, 0)
		require.NoError(t, err)
		require.Equal(t, dir, got)
		require.FileExists(t, filepath.Join(old, stateFile), "left alone")
	})
	t.Run("a folder that cannot move stays in use, whole", func(t *testing.T) {
		cfg := t.TempDir()
		dir, old := filepath.Join(cfg, "cr-sidekick"), filepath.Join(cfg, "chronicle-sidekick")
		put(t, filepath.Join(old, stateFile), "{}")
		put(t, filepath.Join(dir, "something"), "of the user's")
		got, err := migrateDir(dir, old, 0)
		require.Error(t, err)
		require.Equal(t, old, got)
		require.Equal(t, old, dirInUse(dir, old))
		require.FileExists(t, filepath.Join(old, stateFile))
	})
}

func TestMoveArchives(t *testing.T) {
	t.Parallel()
	wow := t.TempDir()
	old, now := filepath.Join(wow, "ChronicleSidekick"), filepath.Join(wow, "CRSidekick")
	combat, storage := filepath.Join("g", "a_CombatLog.txt"), filepath.Join("g", "storage.lua")
	put(t, filepath.Join(old, combat), "log")
	put(t, filepath.Join(old, storage), "lua")
	path := filepath.Join(t.TempDir(), stateFile)
	st, err := Open(path)
	require.NoError(t, err)
	require.NoError(t, st.Update(func(s *State) {
		s.ArchiveGroups = map[string]ArchiveGroup{"g": {
			ID: "g", InstallDirectory: wow, Pending: true, CreatedAt: time.Now(),
			Files:    []string{filepath.Join(old, combat), filepath.Join(old, storage)},
			Snapshot: &ArchiveSnapshot{CombatPath: filepath.Join(old, combat), StoragePath: filepath.Join(old, storage)},
		}}
	}))

	installs, err := st.MoveArchives()
	require.NoError(t, err)
	require.Equal(t, []string{wow}, installs)
	require.NoDirExists(t, old)
	st, err = Open(path)
	require.NoError(t, err)
	group := st.Get().ArchiveGroups["g"]
	require.Equal(t, []string{filepath.Join(now, combat), filepath.Join(now, storage)}, group.Files)
	require.Equal(t, ArchiveSnapshot{CombatPath: filepath.Join(now, combat), StoragePath: filepath.Join(now, storage)}, *group.Snapshot)
	require.FileExists(t, group.Snapshot.CombatPath)
	require.True(t, group.Pending)
}

// Not parallel: the keyring mock is global.
func TestSignInsMoveToTheNewKeychainName(t *testing.T) {
	keyring.MockInit()
	require.NoError(t, keyring.Set("chronicle-sidekick", "cr-loot", "loot"))
	require.NoError(t, keyring.Set("chronicle-sidekick", "foreverlogs", "logs"))
	require.NoError(t, keyring.Set("chronicle-sidekick", "default", "token"))

	value, err := LoadCRLootCredentials()
	require.NoError(t, err)
	require.Equal(t, "loot", value)
	moved, err := keyring.Get("cr-sidekick", "cr-loot")
	require.NoError(t, err)
	require.Equal(t, "loot", moved)
	_, err = keyring.Get("chronicle-sidekick", "cr-loot")
	require.ErrorIs(t, err, keyring.ErrNotFound)

	require.NoError(t, SaveForeverLogsCredentials("newer"))
	_, err = keyring.Get("chronicle-sidekick", "foreverlogs")
	require.ErrorIs(t, err, keyring.ErrNotFound)

	require.NoError(t, DeleteToken())
	token, err := LoadToken()
	require.NoError(t, err)
	require.Nil(t, token, "a removed sign-in does not come back from the old name")
	require.NoError(t, DeleteToken())
	require.NoError(t, DeleteCRLootCredentials())
	value, err = LoadCRLootCredentials()
	require.NoError(t, err)
	require.Empty(t, value)

	keyring.MockInitWithError(errors.New("locked"))
	_, err = LoadCRLootCredentials()
	require.Error(t, err)
	keyring.MockInit()
}
