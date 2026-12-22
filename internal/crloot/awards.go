package crloot

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/addon"
)

// SavedVariablesFile is the addon's account-wide SavedVariables file, as the game names it after the addon's
// folder. Before the rename it was ChronicleCompanionForever.lua; savedVariablesPaths reads whichever the installed
// addon writes (addon.SavedVariablesFiles).
const SavedVariablesFile = addon.Folder + ".lua"

// The addon's SavedVariables global, and its name before the addon's 1.20.0. The addon still saves under both while
// the LootSync.lua it finds is of a Sidekick before 0.39.0, which knows only the old name; so where a file has both,
// the old one is the one in use (and the one an old Sidekick changed).
const (
	dbGlobal    = "ChainReactionCompanionDB"
	oldDBGlobal = "ChronicleCompanionForeverDB"
)

// savedDB is the addon's data in the globals of its SavedVariables file.
func savedDB(globals map[string]any) (*Table, bool) {
	if db, ok := globals[oldDBGlobal].(*Table); ok {
		return db, true
	}
	db, ok := globals[dbGlobal].(*Table)
	return db, ok
}

// Award is one loot award the addon recorded, as POST /api/loot/awards takes it.
type Award struct {
	UID      string `json:"uid"`
	Raid     int64  `json:"raid"`
	Zone     int64  `json:"zone"`
	Item     int64  `json:"item"`
	ItemName string `json:"itemName"`
	Name     string `json:"name"`
	Slug     string `json:"slug"`
	Kind     string `json:"kind"`
	Roll     int64  `json:"roll"`
	At       int64  `json:"at"`
	By       string `json:"by"`
	Deleted  bool   `json:"deleted"`
	// Changed is when the addon last changed the award; it is part of the
	// fingerprint but not of the upload.
	Changed int64 `json:"-"`
}

// Fingerprint identifies this version of the award: every field the addon
// saves, Changed included.
func (a Award) Fingerprint() string {
	body, _ := json.Marshal([]any{
		a.UID, a.Raid, a.Zone, a.Item, a.ItemName, a.Name, a.Slug, a.Kind, a.Roll, a.At, a.By, a.Changed, a.Deleted,
	})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:16])
}

// errNoDB means the file has no ChainReactionCompanionDB, which WoW never
// writes for this addon: the file is being written or is not the addon's.
var errNoDB = errors.New(dbGlobal + " not found")

// AwardsFromSavedVariables decodes ChainReactionCompanionDB.loot.Awards.
// Every other key, collections included, is ignored. Awards without a Uid are
// skipped.
func AwardsFromSavedVariables(src []byte) ([]Award, error) {
	d, err := decodeSaved(src)
	return d.awards, err
}

func awardsFromDB(db *Table) []Award {
	loot, _ := db.Get("loot").(*Table)
	var out []Award
	for _, t := range tableList(loot.Get("Awards")) {
		a := Award{
			UID:      luaText(t.Get("Uid")),
			Raid:     luaInt(t.Get("Raid")),
			Zone:     luaInt(t.Get("Zone")),
			Item:     luaInt(t.Get("Item")),
			ItemName: luaText(t.Get("ItemName")),
			Name:     luaText(t.Get("Name")),
			Slug:     luaText(t.Get("Slug")),
			Kind:     luaText(t.Get("Kind")),
			Roll:     luaInt(t.Get("Roll")),
			At:       luaInt(t.Get("At")),
			By:       luaText(t.Get("By")),
			Changed:  luaInt(t.Get("Changed")),
			Deleted:  t.Get("Deleted") == true,
		}
		if a.UID == "" {
			continue
		}
		out = append(out, a)
	}
	return out
}

func luaText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

func luaInt(v any) int64 {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Abs(x) > 1<<62 {
			return 0
		}
		return int64(math.Round(x))
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

// savedFile caches the data of one SavedVariables file by its size and time.
type savedFile struct {
	size      int64
	modTime   time.Time
	awards    []Award
	raidEdits []RaidEdit
	signups   []GameSignup
	orders    []GameOrder
	kills     []BossKill
	guild     GuildData
	// game holds the game data buckets, made for the install gameEnv names
	// ("" when they were left out: the switch is off or the install is not
	// WoW Forever's).
	game    []gameBucket
	gameEnv string
	ok      bool   // the cached data is from the current size and time
	failed  string // the size/time whose read failure was logged
}

// savedVariablesPaths lists the addon's SavedVariables file in each account of an install,
// WTF/Account/*/SavedVariables/<name>: per account the first of addon.SavedVariablesFiles that exists, so the
// installed addon's file (ChainReactionCompanion.lua, or ChronicleCompanionForever.lua while the old addon is
// installed), else the other name's. ReadDir, not Glob: folder names may hold glob characters. ok is false when
// the account folder exists but cannot be listed.
func savedVariablesPaths(installDir string) (paths []string, ok bool) {
	accountRoot := filepath.Join(installDir, "WTF", "Account")
	entries, err := os.ReadDir(accountRoot)
	if err != nil {
		return nil, errors.Is(err, os.ErrNotExist)
	}
	names := addon.SavedVariablesFiles(installDir)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		for _, name := range names {
			path := filepath.Join(accountRoot, entry.Name(), "SavedVariables", name)
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				paths = append(paths, path)
				break
			}
		}
	}
	return paths, true
}

// mergeAwards keeps one version per Uid: the most recently changed, so a
// stale copy of an account folder cannot undo a newer change.
func mergeAwards(files map[string]*savedFile) map[string]Award {
	out := map[string]Award{}
	for _, f := range files {
		for _, a := range f.awards {
			old, ok := out[a.UID]
			if !ok || a.Changed > old.Changed || a.Changed == old.Changed && a.Fingerprint() > old.Fingerprint() {
				out[a.UID] = a
			}
		}
	}
	return out
}
