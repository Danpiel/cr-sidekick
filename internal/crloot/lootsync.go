package crloot

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Danpiel/cr-sidekick/internal/addon"
)

// AddonFolder is the WoW Forever addon that carries the loot module, Chain Reaction Companion. Before the rename
// its folder was ChronicleCompanionForever; LootSyncPath writes into whichever is installed.
const AddonFolder = addon.Folder

// LootSyncFile is the addon file Sidekick rewrites with the site's reserves.
const LootSyncFile = "LootSync.lua"

const shaPrefix = "-- sha256:"

// The global of LootSync.lua. The last line gives the data its old name too, for the addon before 1.20.0. The addon
// takes lootSyncGlobal as the sign that this Sidekick knows ChainReactionCompanionDB (savedDB).
const (
	lootSyncGlobal = "ChainReactionLootSync"
	lootSyncAlias  = "ChronicleLootSync = " + lootSyncGlobal + " -- for the addon before 1.20.0\n"
)

// SyncResponse is the answer of GET /api/loot/sync.
type SyncResponse struct {
	Version   int64   `json:"version"`
	Site      string  `json:"site"`
	Guild     string  `json:"guild"`
	Generated int64   `json:"generated"`
	Raids     []Raid  `json:"raids"`
	Events    []Event `json:"events"`
	// Crafts and Orders come from a site that has craft orders; an older one sends
	// neither, which is the same as none.
	Crafts Crafts       `json:"crafts"`
	Orders []CraftOrder `json:"orders"`
}

// Event is one of the guild's upcoming site events (docs/cr-guild-sync.md).
type Event struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Starts   int64  `json:"starts"`
	Kind     string `json:"kind"`
	ZoneName string `json:"zoneName"`
	Signups  int64  `json:"signups"`
	URL      string `json:"url"`
	// Calendar reports whether the in-game calendar the site last received
	// has a matching event.
	Calendar bool `json:"calendar"`
}

// Raid is one raid the site offers for reserves.
type Raid struct {
	ID       int64           `json:"id"`
	Title    string          `json:"title"`
	Zone     int64           `json:"zone"`
	Instance int64           `json:"instance"`
	ZoneName string          `json:"zoneName"`
	Starts   int64           `json:"starts"`
	Status   string          `json:"status"`
	SR       int64           `json:"sr"`
	Reserves []Reserve       `json:"reserves"`
	Hard     []HardReserve   `json:"hard"`
	Awards   []SiteAward     `json:"awards"`
	Signups  []Signup        `json:"signups"`
	Declined []Declined      `json:"declined"`
	Locks    int64           `json:"locks"` // when the site closes the soft reserves by itself (Unix seconds), 0 for none
	Loot     []LootGroup     `json:"loot"`  // the loot list for soft reserves, boss by boss
	Items    map[string]Item `json:"items"`
}

// Signup is a character signed up for the raid who comes (status "yes") or
// may come ("maybe"), for the addon's invites.
type Signup struct {
	Name   string `json:"name"`
	Slug   string `json:"slug"`
	Status string `json:"status"`
	// Role is "tank", "healer" or "dps".
	Role string `json:"role"`
	// Group is the raid group an officer put the character in, from 1; 0 for
	// none.
	Group int64 `json:"group"`
	// Spec is the site spec key the character comes as, "" when none was
	// chosen (or the site is from before specs).
	Spec string `json:"spec"`
	// SRChanged is when the character last changed its own soft reserves
	// (Unix seconds), 0 for never or a site from before it: taking a reserve
	// back or swapping one waits five minutes after it, in game as on the site.
	SRChanged int64 `json:"srChanged"`
	// Guest marks a random from outside the guild an officer signed up in game
	// with the item they told them: the addon lists them apart. Written only
	// when set.
	Guest bool `json:"guest,omitempty"`
}

// Declined is a character who said they cannot come: not to invite, but a
// member's addon shows them their own answer.
type Declined struct {
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// LootGroup is one group of the raid's loot list: a boss's reservable drops,
// or the site's own groups for items several bosses drop and items added by
// hand.
type LootGroup struct {
	Boss  string  `json:"boss"`
	Items []int64 `json:"items"`
}

// Uploaded tells the addon what is on the site (docs/cr-guild-sync.md): per
// part, the modification time (Unix seconds) of the newest SavedVariables file
// whose entries of that part all got an answer from the site; 0 for none.
type Uploaded struct {
	Awards   int64 `json:"awards"`
	Roster   int64 `json:"roster"`
	Bank     int64 `json:"bank"`
	Calendar int64 `json:"calendar"`
	// Raids is of the raid edits (docs/cr-loot-sync.md): it moves only in a
	// pass whose sync answer came after the edits were taken, so once it is at
	// least an edit's Changed, the raids in LootSync.lua show that edit.
	Raids int64 `json:"raids"`
	// Signups is the same for the signups taken in game: once it is at least
	// a signup's Changed, the raids in LootSync.lua show that signup.
	Signups int64 `json:"signups"`
	// Orders is the same for the craft orders taken in game: once it is at
	// least an order record's Changed, the orders in LootSync.lua show it.
	Orders int64 `json:"orders"`
	// Kills is the same for the boss kills seen in game: once it is at least
	// the time the game saved a kill, the site has that version of it and the
	// raids' loot lists in LootSync.lua show its effect.
	Kills int64 `json:"kills"`
}

// written is u as a LootSync.lua with the switches f holds it: a switched-off
// part is 0.
func (u Uploaded) written(f Features) Uploaded {
	if !f.Loot {
		u.Awards, u.Raids, u.Signups, u.Orders, u.Kills = 0, 0, 0, 0, 0
	}
	if !f.Roster {
		u.Roster = 0
	}
	if !f.Bank {
		u.Bank = 0
	}
	if !f.Calendar {
		u.Calendar = 0
	}
	return u
}

// Reserve is one soft reserve.
type Reserve struct {
	Item int64  `json:"item"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// HardReserve is an item the raid keeps out of rolls.
type HardReserve struct {
	Item int64  `json:"item"`
	Note string `json:"note"`
}

// SiteAward is an award the site already has, for the +1 counts.
type SiteAward struct {
	UID  string `json:"uid"`
	Item int64  `json:"item"`
	Name string `json:"name"`
	Slug string `json:"slug"`
	Kind string `json:"kind"`
	At   int64  `json:"at"`
}

// Item names an item the raid's lists mention.
type Item struct {
	Name    string `json:"name"`
	Quality int64  `json:"quality"`
}

// normalized returns the raids with absent lists as empty ones, so a missing
// and an empty list hash and render the same.
func normalizedRaids(raids []Raid) []Raid {
	out := make([]Raid, len(raids))
	for i, r := range raids {
		if r.Reserves == nil {
			r.Reserves = []Reserve{}
		}
		if r.Hard == nil {
			r.Hard = []HardReserve{}
		}
		if r.Awards == nil {
			r.Awards = []SiteAward{}
		}
		if r.Signups == nil { // a site from before signups
			r.Signups = []Signup{}
		}
		if r.Declined == nil { // a site from before declined, loot and locks
			r.Declined = []Declined{}
		}
		loot := make([]LootGroup, len(r.Loot))
		for j, g := range r.Loot {
			if g.Items == nil {
				g.Items = []int64{}
			}
			loot[j] = g
		}
		r.Loot = loot // a copy: the answer's own groups stay as they came
		if r.Items == nil {
			r.Items = map[string]Item{}
		}
		out[i] = r
	}
	return out
}

func normalizedEvents(events []Event) []Event {
	if events == nil {
		return []Event{}
	}
	return events
}

// canonicalJSON is compact JSON without HTML escaping.
func canonicalJSON(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v) // plain structs always encode
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// LootSyncSHA256 is the hex SHA-256 of the canonical JSON of what a
// LootSync.lua holds:
// {"raids":[…],"events":[…],"features":{…},"uploaded":{…},"crafts":{…},"orders":[…],"global":"ChainReactionLootSync"}
// compact, in the contracts' field order, object keys of items sorted, absent
// lists as [] and {}, and no HTML escaping. raids, events and up are those
// written, so empty or 0 for a switched-off feature.
func LootSyncSHA256(raids []Raid, events []Event, f Features, up Uploaded, crafts Crafts, orders []CraftOrder) string {
	return sha256Hex(canonicalJSON(struct {
		Raids    []Raid       `json:"raids"`
		Events   []Event      `json:"events"`
		Features Features     `json:"features"`
		Uploaded Uploaded     `json:"uploaded"`
		Crafts   Crafts       `json:"crafts"`
		Orders   []CraftOrder `json:"orders"`
		Global   string       `json:"global"` // so a file with the old global alone is written anew
	}{normalizedRaids(raids), normalizedEvents(events), f, up, normalizedCrafts(crafts), normalizedOrders(orders), lootSyncGlobal}))
}

// partSHA256 hashes one list of the file, to tell which part changed.
func partSHA256(v any) string { return sha256Hex(canonicalJSON(v)) }

// lootSyncParts are the raids and events a LootSync.lua gets with f.
func lootSyncParts(sync *SyncResponse, f Features) ([]Raid, []Event) {
	raids, events := []Raid{}, []Event{}
	if f.Loot {
		raids = normalizedRaids(sync.Raids)
	}
	if f.Events {
		events = normalizedEvents(sync.Events)
	}
	return raids, events
}

// RenderLootSync returns LootSync.lua for a sync answer from server with the
// switches f and the upload times up, and the hash written on its sha256 line.
// A switched-off loot writes raids = {}, switched-off events events = {}, and
// a switched-off part of up 0.
func RenderLootSync(server string, sync *SyncResponse, f Features, up Uploaded) ([]byte, string) {
	raids, events := lootSyncParts(sync, f)
	up = up.written(f)
	crafts, orders := normalizedCrafts(sync.Crafts), normalizedOrders(sync.Orders)
	sum := LootSyncSHA256(raids, events, f, up, crafts, orders)
	var b strings.Builder
	b.WriteString("-- CR Sidekick: Chain Reaction loot from " + commentText(server) + ". Do not edit: Sidekick rewrites it.\n")
	b.WriteString(shaPrefix + sum + "\n")
	b.WriteString(lootSyncGlobal + " = {\n")
	fmt.Fprintf(&b, "\tversion = %d,\n", sync.Version)
	fmt.Fprintf(&b, "\tsite = %s,\n", luaString(sync.Site))
	fmt.Fprintf(&b, "\tguild = %s,\n", luaString(sync.Guild))
	fmt.Fprintf(&b, "\tgenerated = %d,\n", sync.Generated)
	fmt.Fprintf(&b, "\tfeatures = { loot = %t, roster = %t, bank = %t, calendar = %t, events = %t, gamedata = %t },\n",
		f.Loot, f.Roster, f.Bank, f.Calendar, f.Events, f.GameData)
	fmt.Fprintf(&b, "\tuploaded = { awards = %d, roster = %d, bank = %d, calendar = %d, raids = %d, signups = %d, orders = %d, kills = %d },\n",
		up.Awards, up.Roster, up.Bank, up.Calendar, up.Raids, up.Signups, up.Orders, up.Kills)
	if len(raids) == 0 {
		b.WriteString("\traids = {},\n")
	} else {
		b.WriteString("\traids = {\n")
		for _, r := range raids {
			writeRaid(&b, r)
		}
		b.WriteString("\t},\n")
	}
	if len(events) == 0 {
		b.WriteString("\tevents = {},\n")
	} else {
		b.WriteString("\tevents = {\n")
		for _, e := range events {
			fmt.Fprintf(&b, "\t\t{ id = %s, title = %s, starts = %d, kind = %s, zoneName = %s,\n",
				luaString(e.ID), luaString(e.Title), e.Starts, luaString(e.Kind), luaString(e.ZoneName))
			fmt.Fprintf(&b, "\t\t  signups = %d, url = %s, calendar = %t },\n", e.Signups, luaString(e.URL), e.Calendar)
		}
		b.WriteString("\t},\n")
	}
	writeCrafts(&b, crafts)
	writeOrders(&b, orders)
	b.WriteString("}\n" + lootSyncAlias)
	return []byte(b.String()), sum
}

func writeRaid(b *strings.Builder, r Raid) {
	b.WriteString("\t\t{\n")
	fmt.Fprintf(b, "\t\t\tid = %d, title = %s, zone = %d, instance = %d, zoneName = %s,\n",
		r.ID, luaString(r.Title), r.Zone, r.Instance, luaString(r.ZoneName))
	fmt.Fprintf(b, "\t\t\tstarts = %d, status = %s, sr = %d,\n", r.Starts, luaString(r.Status), r.SR)

	reserves := make([]string, len(r.Reserves))
	for i, x := range r.Reserves {
		reserves[i] = fmt.Sprintf("{ item = %d, name = %s, slug = %s }", x.Item, luaString(x.Name), luaString(x.Slug))
	}
	b.WriteString("\t\t\treserves = " + luaList(reserves) + ",\n")

	hard := make([]string, len(r.Hard))
	for i, x := range r.Hard {
		hard[i] = fmt.Sprintf("{ item = %d, note = %s }", x.Item, luaString(x.Note))
	}
	b.WriteString("\t\t\thard = " + luaList(hard) + ",\n")

	awards := make([]string, len(r.Awards))
	for i, x := range r.Awards {
		awards[i] = fmt.Sprintf("{ uid = %s, item = %d, name = %s, slug = %s, kind = %s, at = %d }",
			luaString(x.UID), x.Item, luaString(x.Name), luaString(x.Slug), luaString(x.Kind), x.At)
	}
	b.WriteString("\t\t\tawards = " + luaList(awards) + ",\n")

	signups := make([]string, len(r.Signups))
	for i, x := range r.Signups {
		guest := ""
		if x.Guest {
			guest = ", guest = true"
		}
		signups[i] = fmt.Sprintf("{ name = %s, slug = %s, status = %s, role = %s, group = %d, spec = %s, srChanged = %d%s }",
			luaString(x.Name), luaString(x.Slug), luaString(x.Status), luaString(x.Role), x.Group, luaString(x.Spec), x.SRChanged, guest)
	}
	b.WriteString("\t\t\tsignups = " + luaList(signups) + ",\n")

	declined := make([]string, len(r.Declined))
	for i, x := range r.Declined {
		declined[i] = fmt.Sprintf("{ name = %s, slug = %s }", luaString(x.Name), luaString(x.Slug))
	}
	b.WriteString("\t\t\tdeclined = " + luaList(declined) + ",\n")
	fmt.Fprintf(b, "\t\t\tlocks = %d,\n", r.Locks)

	loot := make([]string, len(r.Loot))
	for i, g := range r.Loot {
		ids := make([]string, len(g.Items))
		for j, id := range g.Items {
			ids[j] = strconv.FormatInt(id, 10)
		}
		loot[i] = fmt.Sprintf("{ boss = %s, items = %s }", luaString(g.Boss), luaList(ids))
	}
	b.WriteString("\t\t\tloot = " + luaList(loot) + ",\n")

	// Item ids are numeric keys, in ascending order. A key that is not an
	// integer (the contract has none) stays a string key, after the numbers.
	type itemKey struct {
		id      int64
		numeric bool
		raw     string
	}
	keys := make([]itemKey, 0, len(r.Items))
	for raw := range r.Items {
		id, err := strconv.ParseInt(raw, 10, 64)
		keys = append(keys, itemKey{id: id, numeric: err == nil, raw: raw})
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].numeric != keys[j].numeric {
			return keys[i].numeric
		}
		if keys[i].numeric && keys[i].id != keys[j].id {
			return keys[i].id < keys[j].id
		}
		return keys[i].raw < keys[j].raw
	})
	items := make([]string, len(keys))
	for i, k := range keys {
		key := "[" + luaString(k.raw) + "]"
		if k.numeric {
			key = "[" + strconv.FormatInt(k.id, 10) + "]"
		}
		it := r.Items[k.raw]
		items[i] = fmt.Sprintf("%s = { name = %s, quality = %d }", key, luaString(it.Name), it.Quality)
	}
	b.WriteString("\t\t\titems = " + luaList(items) + ",\n")
	b.WriteString("\t\t},\n")
}

func luaList(entries []string) string {
	if len(entries) == 0 {
		return "{}"
	}
	return "{ " + strings.Join(entries, ", ") + " }"
}

// luaString quotes s as a Lua literal: \\, \", \n and \r escaped, every other
// control byte as a three-digit \ddd, and UTF-8 passed through unchanged.
func luaString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			b.WriteString(`\\`)
		case c == '"':
			b.WriteString(`\"`)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\r':
			b.WriteString(`\r`)
		case c < 0x20 || c == 0x7f:
			fmt.Fprintf(&b, `\%03d`, c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// commentText keeps a value on its comment line.
func commentText(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// LootSyncPath is where an install's addon reads the site's reserves: in the addon folder the install has, under
// the current name first, else the old one (addon.InstalledFolder); under the current name when it has neither.
func LootSyncPath(installDir string) string {
	folder := addon.InstalledFolder(installDir)
	if folder == "" {
		folder = AddonFolder
	}
	return filepath.Join(installDir, "Interface", "AddOns", folder, LootSyncFile)
}

// WriteLootSync replaces the install's LootSync.lua with content when the
// addon folder exists and the file's sha256 line differs from sum. It reports
// whether the file was written; a missing addon folder is not an error.
func WriteLootSync(installDir string, content []byte, sum string) (bool, error) {
	path := LootSyncPath(installDir)
	dir := filepath.Dir(path)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return false, nil
	}
	if existing, err := os.ReadFile(path); err == nil && fileSHA(existing) == sum {
		return false, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	tmp, err := os.CreateTemp(dir, ".LootSync-*.tmp")
	if err != nil {
		return false, err
	}
	tmpPath := tmp.Name()
	_, err = tmp.Write(content)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmpPath, path)
	}
	if err != nil {
		_ = os.Remove(tmpPath)
		return false, err
	}
	return true, nil
}

// fileSHA returns the hash on a LootSync.lua's sha256 line, or "".
func fileSHA(content []byte) string {
	for i, line := range strings.SplitN(string(content), "\n", 4) {
		if i == 3 {
			break
		}
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, shaPrefix) {
			return strings.TrimSpace(strings.TrimPrefix(line, shaPrefix))
		}
	}
	return ""
}
