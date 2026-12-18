package crloot

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// MaxGuildEntriesPerRequest is the most roster events, bank log entries or
// calendar events one guild upload takes.
const MaxGuildEntriesPerRequest = 200

// GuildData is ChronicleCompanionForeverDB.guild of one SavedVariables file.
type GuildData struct {
	Roster   []RosterEvent
	Bank     *BankSnapshot
	BankLog  []BankLogEntry
	Calendar *CalendarSnapshot
}

// RosterEvent is one roster change the addon saw, as POST /api/guild/roster
// takes it (without the guild, which the request carries).
type RosterEvent struct {
	UID   string `json:"uid"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Actor string `json:"actor"`
	Rank  string `json:"rank"`
	At    int64  `json:"at"`
	Guild string `json:"-"`
}

// Fingerprint identifies this version of the event.
func (e RosterEvent) Fingerprint() string {
	return fingerprint(e.UID, e.Kind, e.Name, e.Actor, e.Rank, e.At, e.Guild)
}

// BankSnapshot is the addon's last look at the guild bank.
type BankSnapshot struct {
	At    int64
	Guild string
	// Money is in copper, -1 when the client did not see it.
	Money int64
	// Tabs are the tabs the player could view.
	Tabs []BankTab
}

func (b *BankSnapshot) fingerprint() string {
	return fingerprint(b.At, b.Guild, b.Money, b.Tabs)
}

// BankTab is one guild bank tab.
type BankTab struct {
	Index int64      `json:"index"`
	Name  string     `json:"name"`
	Icon  int64      `json:"icon"`
	Items []BankItem `json:"items"`
}

// BankItem is one occupied slot of a tab.
type BankItem struct {
	Slot  int64  `json:"slot"`
	Item  int64  `json:"item"`
	Count int64  `json:"count"`
	Name  string `json:"name"`
}

// BankLogEntry is one guild bank transaction.
type BankLogEntry struct {
	UID      string `json:"uid"`
	Tab      int64  `json:"tab"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Item     int64  `json:"item"`
	ItemName string `json:"itemName"`
	Count    int64  `json:"count"`
	Money    int64  `json:"money"`
	ToTab    int64  `json:"toTab"`
	At       int64  `json:"at"`
	// Guild is the guild of the bank snapshot saved with the entry: the log
	// has no guild of its own.
	Guild string `json:"-"`
}

// Fingerprint identifies this version of the entry.
func (e BankLogEntry) Fingerprint() string {
	return fingerprint(e.UID, e.Tab, e.Kind, e.Name, e.Item, e.ItemName, e.Count, e.Money, e.ToTab, e.At, e.Guild)
}

// CalendarSnapshot is the addon's last read of the guild calendar.
type CalendarSnapshot struct {
	At     int64
	Guild  string
	From   int64
	To     int64
	Events []CalendarEvent
}

func (c *CalendarSnapshot) fingerprint() string {
	return fingerprint(c.At, c.Guild, c.From, c.To, c.Events)
}

// CalendarEvent is one guild event or announcement of the in-game calendar.
type CalendarEvent struct {
	UID          string `json:"uid"`
	Title        string `json:"title"`
	CalendarType string `json:"calendarType"`
	Type         string `json:"type"`
	Starts       int64  `json:"starts"`
	Creator      string `json:"creator"`
	Description  string `json:"description"`
}

func fingerprint(fields ...any) string {
	body, _ := json.Marshal(fields)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:16])
}

// GuildFromSavedVariables decodes ChronicleCompanionForeverDB.guild. Entries
// without a Uid are skipped.
func GuildFromSavedVariables(src []byte) (GuildData, error) {
	d, err := decodeSaved(src)
	return d.guild, err
}

// savedData is what one SavedVariables file holds for Sidekick.
type savedData struct {
	awards    []Award
	raidEdits []RaidEdit
	signups   []GameSignup
	orders    []GameOrder
	kills     []BossKill
	guild     GuildData
	gameData  *Table // ChainReactionCompanionGameData, nil when the file has none
}

// decodeSaved reads the loot awards, the raid edits, the signups, craft orders
// and boss kills taken in game, the guild data and the game data of one file.
func decodeSaved(src []byte) (savedData, error) {
	globals, err := DecodeSavedVariables(src)
	if err != nil {
		return savedData{}, err
	}
	db, ok := globals[dbGlobal].(*Table)
	if !ok {
		return savedData{}, errNoDB
	}
	gameData, _ := globals[gameDataGlobal].(*Table)
	return savedData{awards: awardsFromDB(db), raidEdits: raidEditsFromDB(db), signups: signupsFromDB(db), orders: ordersFromDB(db),
		kills: killsFromDB(db), guild: guildFromDB(db), gameData: gameData}, nil
}

func guildFromDB(db *Table) GuildData {
	g, _ := db.Get("guild").(*Table)
	var out GuildData
	for _, v := range tableList(g.Get("Roster")) {
		e := RosterEvent{
			UID:   luaText(v.Get("Uid")),
			Kind:  luaText(v.Get("Kind")),
			Name:  luaText(v.Get("Name")),
			Actor: luaText(v.Get("Actor")),
			Rank:  luaText(v.Get("Rank")),
			Guild: luaText(v.Get("Guild")),
			At:    luaInt(v.Get("At")),
		}
		if e.UID != "" {
			out.Roster = append(out.Roster, e)
		}
	}
	if b, ok := g.Get("Bank").(*Table); ok {
		snap := &BankSnapshot{At: luaInt(b.Get("At")), Guild: luaText(b.Get("Guild")), Money: -1, Tabs: []BankTab{}}
		if b.Get("Money") != nil {
			snap.Money = luaInt(b.Get("Money"))
		}
		for _, t := range tableList(b.Get("Tabs")) {
			tab := BankTab{Index: luaInt(t.Get("Index")), Name: luaText(t.Get("Name")), Icon: luaInt(t.Get("Icon")), Items: []BankItem{}}
			for _, it := range tableList(t.Get("Items")) {
				tab.Items = append(tab.Items, BankItem{
					Slot: luaInt(it.Get("Slot")), Item: luaInt(it.Get("Item")), Count: luaInt(it.Get("Count")), Name: luaText(it.Get("Name")),
				})
			}
			snap.Tabs = append(snap.Tabs, tab)
		}
		out.Bank = snap
	}
	guild := ""
	if out.Bank != nil {
		guild = out.Bank.Guild
	}
	for _, v := range tableList(g.Get("BankLog")) {
		e := BankLogEntry{
			UID:      luaText(v.Get("Uid")),
			Tab:      luaInt(v.Get("Tab")),
			Kind:     luaText(v.Get("Kind")),
			Name:     luaText(v.Get("Name")),
			Item:     luaInt(v.Get("Item")),
			ItemName: luaText(v.Get("ItemName")),
			Count:    luaInt(v.Get("Count")),
			Money:    luaInt(v.Get("Money")),
			ToTab:    luaInt(v.Get("ToTab")),
			At:       luaInt(v.Get("At")),
			Guild:    guild,
		}
		if e.UID != "" {
			out.BankLog = append(out.BankLog, e)
		}
	}
	if c, ok := g.Get("Calendar").(*Table); ok {
		snap := &CalendarSnapshot{
			At: luaInt(c.Get("At")), Guild: luaText(c.Get("Guild")), From: luaInt(c.Get("From")), To: luaInt(c.Get("To")),
			Events: []CalendarEvent{},
		}
		for _, v := range tableList(c.Get("Events")) {
			snap.Events = append(snap.Events, CalendarEvent{
				UID:          luaText(v.Get("Uid")),
				Title:        luaText(v.Get("Title")),
				CalendarType: luaText(v.Get("CalendarType")),
				Type:         luaText(v.Get("Type")),
				Starts:       luaInt(v.Get("Starts")),
				Creator:      luaText(v.Get("Creator")),
				Description:  luaText(v.Get("Description")),
			})
		}
		out.Calendar = snap
	}
	return out
}

// tableList returns the tables among a list's values; anything else is empty.
func tableList(v any) []*Table {
	t, _ := v.(*Table)
	var out []*Table
	for _, x := range t.Values() {
		if xt, ok := x.(*Table); ok {
			out = append(out, xt)
		}
	}
	return out
}

// savedScan is everything the SavedVariables files hold, merged.
type savedScan struct {
	ran bool
	// complete is false when a file could not be read: uids missing from the
	// scan may still exist.
	complete  bool
	awards    map[string]Award
	raidEdits map[string]RaidEdit
	signups   map[string]GameSignup
	orders    map[string]GameOrder
	kills     map[string]BossKill
	roster    map[string]RosterEvent
	bankLog   map[string]BankLogEntry
	banks     map[string]*BankSnapshot     // by guild
	calendars map[string]*CalendarSnapshot // by guild
	game      map[string]gameBucket        // by ledger key
}

// mergeSaved merges every file's data. Of the same uid the newest version
// wins (Changed for awards, signups and orders, At otherwise; for boss kills
// the most complete), and of each guild's bank and calendar the most recent
// look, so a stale copy of an account folder cannot undo a newer change.
func mergeSaved(files map[string]*savedFile) savedScan {
	out := savedScan{
		awards: mergeAwards(files), raidEdits: mergeRaidEdits(files), signups: mergeSignups(files), orders: mergeOrders(files),
		kills: mergeKills(files), game: mergeGameData(files),
		roster: map[string]RosterEvent{}, bankLog: map[string]BankLogEntry{},
		banks: map[string]*BankSnapshot{}, calendars: map[string]*CalendarSnapshot{},
	}
	for _, f := range files {
		for _, e := range f.guild.Roster {
			old, ok := out.roster[e.UID]
			if !ok || e.At > old.At || e.At == old.At && e.Fingerprint() > old.Fingerprint() {
				out.roster[e.UID] = e
			}
		}
		for _, e := range f.guild.BankLog {
			old, ok := out.bankLog[e.UID]
			if !ok || e.At > old.At || e.At == old.At && e.Fingerprint() > old.Fingerprint() {
				out.bankLog[e.UID] = e
			}
		}
		if b := f.guild.Bank; b != nil {
			old := out.banks[b.Guild]
			if old == nil || b.At > old.At || b.At == old.At && b.fingerprint() > old.fingerprint() {
				out.banks[b.Guild] = b
			}
		}
		if c := f.guild.Calendar; c != nil {
			old := out.calendars[c.Guild]
			if old == nil || c.At > old.At || c.At == old.At && c.fingerprint() > old.fingerprint() {
				out.calendars[c.Guild] = c
			}
		}
	}
	return out
}
