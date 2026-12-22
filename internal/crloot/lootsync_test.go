package crloot

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// contractSamples returns the sync answer and the LootSync.lua of docs/cr-loot-sync.md.
func contractSamples(t *testing.T) (*SyncResponse, string) {
	t.Helper()
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "cr-loot-sync.md"))
	require.NoError(t, err)
	text := string(doc)
	jsonBlock := regexp.MustCompile("(?s)```json\n(\\{\n  \"version\": 1,.*?)```").FindStringSubmatch(text)
	require.Len(t, jsonBlock, 2, "sync answer sample")
	luaBlock := regexp.MustCompile("(?s)```lua\n(-- CR Sidekick:.*?)```").FindStringSubmatch(text)
	require.Len(t, luaBlock, 2, "LootSync.lua sample")
	var sync SyncResponse
	require.NoError(t, json.Unmarshal([]byte(jsonBlock[1]), &sync))
	return &sync, luaBlock[1]
}

// guildEvents is the events sample of docs/cr-guild-sync.md.
func guildEvents() []Event {
	return []Event{{ID: "raid-12", Title: "Огненные Недра", Starts: 1796420700, Kind: "raid", ZoneName: "Огненные Недра",
		Signups: 18, URL: "https://cr.danpiel.net/loot/12", Calendar: false}}
}

// runLua runs script with lua5.1 when it is installed, so the game's Lua
// reads the file too. It reports whether it ran.
func runLua(t *testing.T, script string) bool {
	t.Helper()
	lua, err := exec.LookPath("lua5.1")
	if err != nil {
		t.Log("lua5.1 not installed; skipping the Lua check")
		return false
	}
	path := filepath.Join(t.TempDir(), "check.lua")
	require.NoError(t, os.WriteFile(path, []byte(script), 0o644))
	out, err := exec.Command(lua, path).CombinedOutput()
	require.NoError(t, err, string(out))
	require.Equal(t, "ok\n", string(out))
	return true
}

func TestRenderLootSyncMatchesContract(t *testing.T) {
	t.Parallel()
	sync, want := contractSamples(t)
	require.Equal(t, []Signup{{Name: "Тошка", Slug: "тошка-фамилия", Status: "yes", Role: "healer", Group: 2, Spec: "priest_healer", SRChanged: 1764860000}},
		sync.Raids[0].Signups)
	require.Equal(t, []Declined{{Name: "Вася", Slug: "вася-фамилия"}}, sync.Raids[0].Declined)
	require.Equal(t, int64(1764866400), sync.Raids[0].Locks)
	require.Equal(t, []LootGroup{{Boss: "Magmadar", Items: []int64{18203, 17065}}, {Boss: "С нескольких боссов", Items: []int64{18264}}},
		sync.Raids[0].Loot)
	up := Uploaded{Awards: 1796413531, Roster: 1796413531, Bank: 1796410020} // the sample of cr-guild-sync.md
	got, sum := RenderLootSync("https://cr.danpiel.net", sync, AllFeatures(), up)
	require.Regexp(t, "^[0-9a-f]{64}$", sum)
	want = strings.Replace(want, "-- sha256:<hex of the canonical raids JSON>", "-- sha256:"+sum, 1)
	// cr-guild-sync.md adds the switches and the upload times after generated
	// and the events after the raids.
	uploadedLine := "\tuploaded = { awards = 1796413531, roster = 1796413531, bank = 1796410020, calendar = 0, raids = 0, signups = 0, orders = 0, kills = 0 },\n"
	guildDoc, err := os.ReadFile(filepath.Join("..", "..", "docs", "cr-guild-sync.md"))
	require.NoError(t, err)
	require.Contains(t, string(guildDoc), uploadedLine, "the uploaded sample of cr-guild-sync.md")
	want = strings.Replace(want, "\tgenerated = 1764850000,\n",
		"\tgenerated = 1764850000,\n\tfeatures = { loot = true, roster = true, bank = true, calendar = true, events = true, gamedata = true },\n"+uploadedLine, 1)
	want = strings.Replace(want, "\tcrafts = {\n", "\tevents = {},\n\tcrafts = {\n", 1)
	require.Equal(t, want, string(got))
	require.NotContains(t, string(got), "\r")
	require.False(t, strings.HasPrefix(string(got), "\xef\xbb\xbf"))

	// The file is Lua data the decoder (and so the game) reads back.
	globals, err := DecodeSavedVariables(withoutAlias(t, got))
	require.NoError(t, err)
	root := globals[lootSyncGlobal].(*Table)
	raid := root.Get("raids").(*Table).Get(1).(*Table)
	require.Equal(t, "Огненные Недра", raid.Get("zoneName"))
	require.Equal(t, "Choker of the Fire Lord", raid.Get("items").(*Table).Get(18814).(*Table).Get("name"))
	signup := raid.Get("signups").(*Table).Get(1).(*Table)
	require.Equal(t, "тошка-фамилия", signup.Get("slug"))
	require.Equal(t, "healer", signup.Get("role"))
	require.Equal(t, 2.0, signup.Get("group"))
	require.Equal(t, "priest_healer", signup.Get("spec"))
	require.Equal(t, 1764860000.0, signup.Get("srChanged"))
	require.Equal(t, "вася-фамилия", raid.Get("declined").(*Table).Get(1).(*Table).Get("slug"))
	require.Equal(t, 1764866400.0, raid.Get("locks"))
	loot := raid.Get("loot").(*Table)
	require.Equal(t, 2, loot.Len())
	require.Equal(t, "Magmadar", loot.Get(1).(*Table).Get("boss"))
	require.Equal(t, []any{18203.0, 17065.0}, loot.Get(1).(*Table).Get("items").(*Table).Values())
	require.Equal(t, 1796410020.0, root.Get("uploaded").(*Table).Get("bank"))
	require.Equal(t, 0.0, root.Get("uploaded").(*Table).Get("calendar"))
	require.Equal(t, 0.0, root.Get("uploaded").(*Table).Get("signups"))
}

func TestRenderLootSyncEventsAndFeatures(t *testing.T) {
	t.Parallel()
	sync, _ := contractSamples(t)
	sync.Events = guildEvents()
	up := Uploaded{Awards: 10, Roster: 20, Bank: 30, Calendar: 40, Raids: 50, Signups: 60}
	got, sum := RenderLootSync("https://cr.danpiel.net", sync, AllFeatures(), up)
	text := string(got)
	require.Contains(t, text, "\tfeatures = { loot = true, roster = true, bank = true, calendar = true, events = true, gamedata = true },\n"+
		"\tuploaded = { awards = 10, roster = 20, bank = 30, calendar = 40, raids = 50, signups = 60, orders = 0, kills = 0 },\n\traids = {\n")
	require.Contains(t, text, "\t},\n"+
		"\tevents = {\n"+
		"\t\t{ id = \"raid-12\", title = \"Огненные Недра\", starts = 1796420700, kind = \"raid\", zoneName = \"Огненные Недра\",\n"+
		"\t\t  signups = 18, url = \"https://cr.danpiel.net/loot/12\", calendar = false },\n"+
		"\t},\n\tcrafts = {\n")
	require.True(t, strings.HasSuffix(string(withoutAlias(t, got)), "\t},\n}\n"), text)
	require.Equal(t, sum, fileSHA(got))

	globals, err := DecodeSavedVariables(withoutAlias(t, got))
	require.NoError(t, err)
	root := globals[lootSyncGlobal].(*Table)
	event := root.Get("events").(*Table).Get(1).(*Table)
	require.Equal(t, "raid-12", event.Get("id"))
	require.Equal(t, false, event.Get("calendar"))
	require.Equal(t, 18.0, event.Get("signups"))
	require.Equal(t, true, root.Get("features").(*Table).Get("bank"))
	require.Equal(t, true, root.Get("features").(*Table).Get("gamedata"))
	require.Equal(t, 30.0, root.Get("uploaded").(*Table).Get("bank"))

	path := filepath.Join(t.TempDir(), LootSyncFile)
	require.NoError(t, os.WriteFile(path, got, 0o644))
	runLua(t, "dofile("+luaString(path)+")\n"+`local s = ChronicleLootSync
assert(s.version == 1 and s.guild == "Chain Reaction")
assert(s.features.loot == true and s.features.roster == true and s.features.bank == true)
assert(s.features.calendar == true and s.features.events == true and s.features.gamedata == true)
assert(s.uploaded.awards == 10 and s.uploaded.roster == 20 and s.uploaded.bank == 30 and s.uploaded.calendar == 40)
assert(s.uploaded.raids == 50 and s.uploaded.signups == 60)
assert(#s.raids == 1 and s.raids[1].items[18814].name == "Choker of the Fire Lord")
assert(s.raids[1].reserves[1].name == "Тошка" and s.raids[1].awards[1].uid == "site-17")
assert(#s.raids[1].signups == 1 and s.raids[1].signups[1].status == "yes" and s.raids[1].signups[1].group == 2)
assert(s.raids[1].signups[1].spec == "priest_healer")
assert(#s.raids[1].declined == 1 and s.raids[1].declined[1].name == "Вася" and s.raids[1].locks == 1764866400)
assert(#s.raids[1].loot == 2 and s.raids[1].loot[1].boss == "Magmadar" and s.raids[1].loot[1].items[2] == 17065)
assert(s.raids[1].loot[2].boss == "С нескольких боссов" and #s.raids[1].loot[2].items == 1)
assert(#s.events == 1 and s.events[1].id == "raid-12" and s.events[1].title == "Огненные Недра")
assert(s.events[1].starts == 1796420700 and s.events[1].signups == 18 and s.events[1].calendar == false)
print("ok")
`)

	// Switched off: no raids, no events, no upload times, the switches say
	// so; Lua reads it.
	off := Features{Roster: true}
	got, offSum := RenderLootSync("https://cr.danpiel.net", sync, off, up)
	require.NotEqual(t, sum, offSum)
	require.Contains(t, string(got),
		"\tfeatures = { loot = false, roster = true, bank = false, calendar = false, events = false, gamedata = false },\n"+
			"\tuploaded = { awards = 0, roster = 20, bank = 0, calendar = 0, raids = 0, signups = 0, orders = 0, kills = 0 },\n\traids = {},\n\tevents = {},\n\tcrafts = {\n")
	require.Contains(t, string(got), "\torders = {\n\t\t{ id = 42,", "the crafts catalog and the orders are not part of the loot switch")
	require.Equal(t, offSum, LootSyncSHA256(nil, nil, off, Uploaded{Roster: 20}, sync.Crafts, sync.Orders))
	require.NoError(t, os.WriteFile(path, got, 0o644))
	runLua(t, "dofile("+luaString(path)+")\n"+`local s = ChronicleLootSync
assert(s.features.loot == false and s.features.roster == true and s.features.events == false and s.features.gamedata == false)
assert(s.uploaded.awards == 0 and s.uploaded.roster == 20 and s.uploaded.raids == 0 and s.uploaded.signups == 0)
assert(next(s.raids) == nil and next(s.events) == nil)
print("ok")
`)
}

func TestRenderLootSyncEmptyAndEscaped(t *testing.T) {
	t.Parallel()
	got, sum := RenderLootSync("https://cr.danpiel.net", &SyncResponse{Version: 1, Site: "https://cr.danpiel.net", Guild: "Chain Reaction", Generated: 5}, AllFeatures(), Uploaded{})
	require.Contains(t, string(got), "\tuploaded = { awards = 0, roster = 0, bank = 0, calendar = 0, raids = 0, signups = 0, orders = 0, kills = 0 },\n\traids = {},\n\tevents = {},\n")
	require.Equal(t, sum, lootSha([]Raid{}, []Event{}, AllFeatures(), Uploaded{}), "absent and empty lists are the same answer")

	raid := Raid{
		ID: 1, Title: "q\"b\\s\nr\r\tz\x7f", ZoneName: "Наксрамас",
		Reserves: []Reserve{{Item: 1, Name: "А"}, {Item: 2, Name: "Б", Slug: "б"}},
		Items:    map[string]Item{"20": {Name: "b"}, "3": {Name: "a"}, "x]": {Name: "odd"}},
	}
	noSignups := Raid{ID: 2, Signups: []Signup{}, Declined: []Declined{}, Loot: []LootGroup{}}
	withSignups := Raid{ID: 3, Signups: []Signup{{Name: "А\"", Slug: "а", Status: "maybe", Role: "tank", Spec: "warrior_protection", SRChanged: 1764860000},
		{Name: "Б", Status: "yes", Role: "dps", Group: 8}, {Name: "Рандом", Slug: "рандом", Status: "yes", Role: "dps", Guest: true}},
		Declined: []Declined{{Name: "В\"", Slug: "в"}, {Name: "Г"}}, Locks: 1764866400,
		Loot: []LootGroup{{Boss: "Ragnaros \"Огненный\"", Items: []int64{17076, 19017}}, {Boss: "Пусто"}}}
	event := Event{ID: "raid-1", Title: "a\"b\n", URL: "https://x/\\"}
	got, _ = RenderLootSync("https://cr.danpiel.net\n",
		&SyncResponse{Version: 1, Raids: []Raid{raid, noSignups, withSignups}, Events: []Event{event}}, AllFeatures(), Uploaded{})
	text := string(got)
	require.Contains(t, text, `title = "q\"b\\s\nr\r\009z\127"`)
	require.Contains(t, text, `reserves = { { item = 1, name = "А", slug = "" }, { item = 2, name = "Б", slug = "б" } },`)
	require.Contains(t, text, "\t\t\thard = {},\n\t\t\tawards = {},\n\t\t\tsignups = {},\n\t\t\tdeclined = {},\n\t\t\tlocks = 0,\n"+
		"\t\t\tloot = {},\n\t\t\titems = { [3]",
		"absent signups, declined, locks and loot (a site from before them) are empty lists and 0")
	require.Contains(t, text, "\t\t\tawards = {},\n\t\t\tsignups = {},\n\t\t\tdeclined = {},\n\t\t\tlocks = 0,\n\t\t\tloot = {},\n\t\t\titems = {},\n")
	require.Contains(t, text, "\t\t\tsignups = { { name = \"А\\\"\", slug = \"а\", status = \"maybe\", role = \"tank\", group = 0, spec = \"warrior_protection\", srChanged = 1764860000 },"+
		" { name = \"Б\", slug = \"\", status = \"yes\", role = \"dps\", group = 8, spec = \"\", srChanged = 0 },"+
		" { name = \"Рандом\", slug = \"рандом\", status = \"yes\", role = \"dps\", group = 0, spec = \"\", srChanged = 0, guest = true } },\n"+
		"\t\t\tdeclined = { { name = \"В\\\"\", slug = \"в\" }, { name = \"Г\", slug = \"\" } },\n"+
		"\t\t\tlocks = 1764866400,\n"+
		"\t\t\tloot = { { boss = \"Ragnaros \\\"Огненный\\\"\", items = { 17076, 19017 } }, { boss = \"Пусто\", items = {} } },\n",
		"a signup without a spec has spec = \"\", a group without items items = {}")
	require.Contains(t, text, `items = { [3] = { name = "a", quality = 0 }, [20] = { name = "b", quality = 0 }, ["x]"] = { name = "odd", quality = 0 } },`)
	require.True(t, strings.HasPrefix(text, "-- CR Sidekick: Chain Reaction loot from https://cr.danpiel.net. Do not edit"))

	globals, err := DecodeSavedVariables(withoutAlias(t, got))
	require.NoError(t, err)
	root := globals[lootSyncGlobal].(*Table)
	decoded := root.Get("raids").(*Table).Get(1).(*Table)
	require.Equal(t, raid.Title, decoded.Get("title"), "escapes round-trip")
	third := root.Get("raids").(*Table).Get(3).(*Table)
	require.Equal(t, "В\"", third.Get("declined").(*Table).Get(1).(*Table).Get("name"))
	require.Equal(t, "Ragnaros \"Огненный\"", third.Get("loot").(*Table).Get(1).(*Table).Get("boss"))
	require.Equal(t, 0, third.Get("loot").(*Table).Get(2).(*Table).Get("items").(*Table).Len())
	decodedEvent := root.Get("events").(*Table).Get(1).(*Table)
	require.Equal(t, event.Title, decodedEvent.Get("title"))
	require.Equal(t, event.URL, decodedEvent.Get("url"))
}

func TestLootSyncSHA256(t *testing.T) {
	t.Parallel()
	all := AllFeatures()
	none := Uploaded{}
	a := []Raid{{ID: 1, Items: map[string]Item{"1": {Name: "x"}, "2": {Name: "y"}}}}
	b := []Raid{{ID: 1, Items: map[string]Item{"2": {Name: "y"}, "1": {Name: "x"}}, Reserves: []Reserve{}, Signups: []Signup{},
		Declined: []Declined{}, Loot: []LootGroup{}}}
	require.Equal(t, lootSha(a, nil, all, none), lootSha(b, []Event{}, all, none), "map order and nil lists do not matter")
	c := []Raid{{ID: 1, Items: map[string]Item{"1": {Name: "x"}, "2": {Name: "z"}}}}
	require.NotEqual(t, lootSha(a, nil, all, none), lootSha(c, nil, all, none))
	d := []Raid{{ID: 1, Items: a[0].Items, Signups: []Signup{{Name: "Тошка", Status: "yes", Role: "healer"}}}}
	require.NotEqual(t, lootSha(a, nil, all, none), lootSha(d, nil, all, none), "signups are covered")
	withSpec := []Raid{{ID: 1, Items: a[0].Items, Signups: []Signup{{Name: "Тошка", Status: "yes", Role: "healer", Spec: "priest_healer"}}}}
	require.NotEqual(t, lootSha(d, nil, all, none), lootSha(withSpec, nil, all, none), "the signups' specs are covered")
	withChange := []Raid{{ID: 1, Items: a[0].Items, Signups: []Signup{{Name: "Тошка", Status: "yes", Role: "healer", Spec: "priest_healer", SRChanged: 1}}}}
	require.NotEqual(t, lootSha(withSpec, nil, all, none), lootSha(withChange, nil, all, none), "the signups' last reserve changes are covered")
	for name, changed := range map[string]Raid{
		"declined": {ID: 1, Items: a[0].Items, Declined: []Declined{{Name: "Вася"}}},
		"locks":    {ID: 1, Items: a[0].Items, Locks: 1764866400},
		"loot":     {ID: 1, Items: a[0].Items, Loot: []LootGroup{{Boss: "Magmadar", Items: []int64{18203}}}},
	} {
		require.NotEqual(t, lootSha(a, nil, all, none), lootSha([]Raid{changed}, nil, all, none), name+" is covered")
	}
	nilGroup := []Raid{{ID: 1, Items: a[0].Items, Loot: []LootGroup{{Boss: "Пусто"}}}}
	emptyGroup := []Raid{{ID: 1, Items: a[0].Items, Loot: []LootGroup{{Boss: "Пусто", Items: []int64{}}}}}
	require.Equal(t, lootSha(nilGroup, nil, all, none), lootSha(emptyGroup, nil, all, none), "a group's absent items are empty")
	require.Nil(t, nilGroup[0].Loot[0].Items, "hashing leaves the answer as it came")
	require.NotEqual(t, lootSha(a, nil, all, none), lootSha(a, guildEvents(), all, none), "events are covered")
	noBank := all
	noBank.Bank = false
	require.NotEqual(t, lootSha(a, nil, all, none), lootSha(a, nil, noBank, none), "the switches are covered")
	require.NotEqual(t, lootSha(a, nil, all, none), lootSha(a, nil, all, Uploaded{Calendar: 1}), "the upload times are covered")
	require.NotEqual(t, lootSha(a, nil, all, none), lootSha(a, nil, all, Uploaded{Signups: 1}), "uploaded.signups is covered")

	// The header is not part of the hash: a new "generated" alone does not rewrite the file.
	_, s1 := RenderLootSync("https://cr.danpiel.net", &SyncResponse{Version: 1, Generated: 1, Raids: a}, all, none)
	_, s2 := RenderLootSync("https://cr.danpiel.net", &SyncResponse{Version: 1, Generated: 2, Raids: a}, all, none)
	require.Equal(t, s1, s2)
	// A switched-off part is not covered: its changes do not rewrite the file.
	off := Features{Events: true}
	_, s3 := RenderLootSync("https://cr.danpiel.net", &SyncResponse{Version: 1, Raids: a}, off, Uploaded{Awards: 1, Bank: 2})
	_, s4 := RenderLootSync("https://cr.danpiel.net", &SyncResponse{Version: 1, Raids: c}, off, Uploaded{Awards: 3, Bank: 4})
	require.Equal(t, s3, s4)
}

func TestWriteLootSync(t *testing.T) {
	t.Parallel()
	install := t.TempDir()
	content, sum := RenderLootSync("https://cr.danpiel.net", &SyncResponse{Version: 1, Raids: []Raid{{ID: 1}}}, AllFeatures(), Uploaded{})

	written, err := WriteLootSync(install, content, sum)
	require.NoError(t, err)
	require.False(t, written, "no addon folder, no file")
	_, err = os.Stat(LootSyncPath(install))
	require.ErrorIs(t, err, os.ErrNotExist)

	addon := filepath.Join(install, "Interface", "AddOns", AddonFolder)
	require.NoError(t, os.MkdirAll(addon, 0o755))
	require.NoError(t, os.WriteFile(LootSyncPath(install), []byte("-- stub shipped with the addon\n"), 0o644))

	written, err = WriteLootSync(install, content, sum)
	require.NoError(t, err)
	require.True(t, written)
	got, err := os.ReadFile(LootSyncPath(install))
	require.NoError(t, err)
	require.Equal(t, content, got)

	// Unchanged: the file is not touched.
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, os.Chtimes(LootSyncPath(install), old, old))
	written, err = WriteLootSync(install, content, sum)
	require.NoError(t, err)
	require.False(t, written)
	info, err := os.Stat(LootSyncPath(install))
	require.NoError(t, err)
	require.True(t, info.ModTime().Equal(old))

	// Changed raids replace it; no temporary file is left behind.
	next, nextSum := RenderLootSync("https://cr.danpiel.net", &SyncResponse{Version: 1, Raids: []Raid{{ID: 2}}}, AllFeatures(), Uploaded{})
	written, err = WriteLootSync(install, next, nextSum)
	require.NoError(t, err)
	require.True(t, written)
	got, err = os.ReadFile(LootSyncPath(install))
	require.NoError(t, err)
	require.Equal(t, next, got)
	entries, err := os.ReadDir(addon)
	require.NoError(t, err)
	require.Len(t, entries, 1)
}
