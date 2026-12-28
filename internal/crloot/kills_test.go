package crloot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// writeSavedKills writes a SavedVariables file with the boss kills seen in game
// and no awards, the way WoW serializes it: Index, Count and Resets the addon
// has not filled in yet are nil, which the game leaves out.
func writeSavedKills(t *testing.T, path string, kills ...BossKill) {
	t.Helper()
	var b strings.Builder
	b.WriteString("\nChronicleCompanionForeverDB = {\n[\"loot\"] = {\n[\"Version\"] = 1,\n[\"Awards\"] = {\n},\n[\"Kills\"] = {\n")
	for i, k := range kills {
		fmt.Fprintf(&b, "{\n[\"Uid\"] = %s,\n[\"Raid\"] = %d,\n[\"Instance\"] = %d,\n[\"Zone\"] = %s,\n[\"Encounter\"] = %d,\n[\"Name\"] = %s,\n",
			luaString(k.UID), k.Raid, k.Instance, luaString(k.Zone), k.Encounter, luaString(k.Name))
		fmt.Fprintf(&b, "[\"At\"] = %d,\n[\"By\"] = %s,\n", k.At, luaString(k.By))
		if k.Index != 0 {
			fmt.Fprintf(&b, "[\"Index\"] = %d,\n", k.Index)
		}
		if k.Count != 0 {
			fmt.Fprintf(&b, "[\"Count\"] = %d,\n", k.Count)
		}
		if k.Resets != 0 {
			fmt.Fprintf(&b, "[\"Resets\"] = %d,\n", k.Resets)
		}
		if k.Group != "" {
			fmt.Fprintf(&b, "[\"Group\"] = %s,\n", luaString(k.Group))
		}
		if k.Lockout != "" {
			fmt.Fprintf(&b, "[\"Lockout\"] = %s,\n", luaString(k.Lockout))
		}
		fmt.Fprintf(&b, "}, -- [%d]\n", i+1)
	}
	b.WriteString("},\n},\n}\n")
	writeFileLater(t, path, b.String())
}

func killsInLedger(h *harness) int {
	n := 0
	for key := range h.st.Get().CRLootSent {
		if strings.HasPrefix(key, killKeyPrefix) {
			n++
		}
	}
	return n
}

// mcKill is a kill of a Molten Core boss in the site's raid 42, as the addon
// records it right after the boss dies: without the raid info's details.
func mcKill(encounter int64, name string, at int64) BossKill {
	return BossKill{UID: fmt.Sprintf("k:42:%d", encounter), Raid: 42, Instance: 409, Zone: "Огненные Недра", Encounter: encounter,
		Name: name, At: at, By: "Данпиэль"}
}

// A boss kill seen in game goes up once per version, again once the addon fills
// in the lockout's details. The site's answer is asked again after it added or
// updated a kill, so LootSync.lua shows the later raids' loot lists without the
// dead bosses together with the upload time that tells the addon the site has
// the kills; when that second answer fails, the time waits for the next pass.
func TestKills(t *testing.T) {
	t.Parallel()
	install := testInstall(t)
	h := newHarness(t, install)
	ctx := context.Background()
	path := savedPath(install, "ACCOUNT1")
	readSync := func() string {
		t.Helper()
		b, err := os.ReadFile(LootSyncPath(install))
		require.NoError(t, err)
		return string(b)
	}
	modTime := func() int64 {
		t.Helper()
		info, err := os.Stat(path)
		require.NoError(t, err)
		return info.ModTime().Unix()
	}
	// The fake site keeps the kills of its raid 42 and, for a new one, leaves
	// the boss off the loot list of its later raid 43 of the same lockout and
	// changes its ETag; a kill it has already, as sent, is unchanged.
	h.site.set(func(f *fakeSite) {
		f.sync.Raids = append(f.sync.Raids, Raid{ID: 43, Title: "MC", Zone: 2717, Instance: 409, ZoneName: "Огненные Недра",
			Starts: 1765000000, Status: "open", SR: 2, Loot: []LootGroup{
				{Boss: "Магмадар", Items: []int64{18203}}, {Boss: "Гееннас", Items: []int64{17065}}, {Boss: "Рагнарос", Items: []int64{17204}},
			}})
		known := map[string]BossKill{"k:42:666": mcKill(666, "Гарр", 1764872000)} // from another officer's Sidekick
		f.killVerdict = func(k BossKill) Result {
			if k.Raid != 42 {
				return Result{UID: k.UID, Status: "rejected", Error: "на сайте нет рейда"}
			}
			old, ok := known[k.UID]
			known[k.UID] = k
			switch {
			case ok && old == k:
				return Result{UID: k.UID, Status: "unchanged", Raid: 42}
			case ok:
				f.etag += "'"
				return Result{UID: k.UID, Status: "updated", Raid: 42}
			}
			r := &f.sync.Raids[1]
			var loot []LootGroup
			for _, g := range r.Loot {
				if g.Boss != k.Name {
					loot = append(loot, g)
				}
			}
			r.Loot = loot
			f.etag += "'"
			return Result{UID: k.UID, Status: "added", Raid: 42}
		}
	})

	magmadar, gehennas := mcKill(664, "Магмадар", 1764870900), mcKill(665, "Гееннас", 1764871500)
	writeSavedKills(t, path, gehennas, magmadar)
	h.svc.Sync(ctx)
	require.Equal(t, [][]BossKill{{magmadar, gehennas}}, h.site.killPosts, "in the order the bosses died")
	require.Equal(t, map[string]any{"kills": []any{
		map[string]any{"uid": "k:42:664", "raid": float64(42), "instance": float64(409), "zone": "Огненные Недра", "encounter": float64(664),
			"name": "Магмадар", "at": float64(1764870900), "by": "Данпиэль"},
		map[string]any{"uid": "k:42:665", "raid": float64(42), "instance": float64(409), "zone": "Огненные Недра", "encounter": float64(665),
			"name": "Гееннас", "at": float64(1764871500), "by": "Данпиэль"},
	}}, h.site.killRaw[0], "index, count and resets are left out while unknown")
	require.Equal(t, 2, h.site.count(func(f *fakeSite) int { return f.syncCalls }), "the answer is asked again after the change")
	text := readSync()
	require.Contains(t, text, "\t\t\tloot = { { boss = \"Рагнарос\", items = { 17204 } } },\n", "the later raid's list without the dead bosses")
	require.Contains(t, text, fmt.Sprintf("signups = 0, orders = 0, kills = %d },", modTime()))
	require.Equal(t, FeatureStatus{At: testNow, Count: 2, Note: NoteKillsUploaded}, h.svc.Status().Feature[FeatureLoot])
	require.Equal(t, magmadar.Fingerprint(), h.st.Get().CRLootSent[killKeyPrefix+"k:42:664"])
	require.Equal(t, 2, killsInLedger(h))
	require.Equal(t, modTime(), h.st.Get().CRLootUploaded["kills"])

	// Nothing new: no upload, one conditional GET. The awards' ledger keeps the
	// kills' keys.
	h.svc.Sync(ctx)
	require.Len(t, h.site.killPosts, 1)
	require.Equal(t, 3, h.site.count(func(f *fakeSite) int { return f.syncCalls }))

	// The client's raid info refreshed and the addon filled in the lockout's
	// details: the kill goes up again, but the second answer fails, so the
	// upload time stays until a pass reads the site after it.
	before := modTime()
	filled := magmadar
	filled.Index, filled.Count, filled.Resets = 2, 10, 1765335600
	filled.Group = "Данпиэль Вечнорастущий:DRUID;Тошка:MAGE"
	writeSavedKills(t, path, filled, gehennas)
	h.site.set(func(f *fakeSite) {
		verdict := f.killVerdict
		f.killVerdict = func(k BossKill) Result {
			f.syncStatus = http.StatusBadGateway
			return verdict(k)
		}
	})
	h.svc.Sync(ctx)
	require.Equal(t, []BossKill{filled}, h.site.killPosts[1], "only the kill that changed")
	require.Equal(t, map[string]any{"kills": []any{map[string]any{
		"uid": "k:42:664", "raid": float64(42), "instance": float64(409), "zone": "Огненные Недра", "encounter": float64(664),
		"name": "Магмадар", "at": float64(1764870900), "by": "Данпиэль", "index": float64(2), "count": float64(10), "resets": float64(1765335600),
		"group": "Данпиэль Вечнорастущий:DRUID;Тошка:MAGE",
	}}}, h.site.killRaw[1])
	require.Contains(t, readSync(), fmt.Sprintf("orders = 0, kills = %d },", before), "not yet")
	require.Equal(t, before, h.st.Get().CRLootUploaded["kills"])
	require.Equal(t, filled.Fingerprint(), h.st.Get().CRLootSent[killKeyPrefix+"k:42:664"], "the site answered the kill itself")

	h.site.set(func(f *fakeSite) { f.syncStatus = 0 })
	h.svc.Sync(ctx)
	require.Len(t, h.site.killPosts, 2, "answered: not sent again")
	require.Contains(t, readSync(), fmt.Sprintf("orders = 0, kills = %d },", modTime()))
	require.Greater(t, modTime(), before)

	// A rejected kill is final for its version and notified; one the site had
	// already is final too. Both count as answered for the upload time, and
	// neither asks the site again.
	gone := BossKill{UID: "k:7:663", Raid: 7, Instance: 409, Zone: "Огненные Недра", Encounter: 663, Name: "Люцифрон", At: 1764875000,
		By: "Данпиэль"}
	garr := mcKill(666, "Гарр", 1764872000)
	calls := h.site.count(func(f *fakeSite) int { return f.syncCalls })
	writeSavedKills(t, path, filled, gehennas, gone, garr)
	h.svc.Sync(ctx)
	require.Equal(t, []BossKill{garr, gone}, h.site.killPosts[2])
	require.Contains(t, h.notes.all(), Notice{Kind: NoticeKillsRejected, Count: 1, Detail: "на сайте нет рейда"})
	require.Equal(t, calls+1, h.site.count(func(f *fakeSite) int { return f.syncCalls }), "nothing changed on the site")
	require.Contains(t, readSync(), fmt.Sprintf("orders = 0, kills = %d },", modTime()))
	require.Equal(t, 4, killsInLedger(h))
	h.svc.Sync(ctx)
	require.Len(t, h.site.killPosts, 3)

	// The addon dropped its kills: the ledger forgets them.
	writeSavedKills(t, path)
	h.svc.Sync(ctx)
	require.Zero(t, killsInLedger(h))

	// With loot switched off nothing goes up and kills is 0 in the file.
	h.setFeatures(Features{Roster: true})
	writeSavedKills(t, path, mcKill(672, "Рагнарос", 1764876000))
	h.svc.Sync(ctx)
	require.Len(t, h.site.killPosts, 3)
	require.Contains(t, readSync(), "calendar = 0, raids = 0, signups = 0, orders = 0, kills = 0 },")
}

// Two accounts' files hold the same kill: the one whose addon already filled in
// the lockout's details goes up, once, and both files then count as answered.
func TestKillsMergedAcrossFiles(t *testing.T) {
	t.Parallel()
	install := testInstall(t)
	require.NoError(t, os.MkdirAll(filepath.Join(install, "WTF", "Account", "ACCOUNT2", "SavedVariables"), 0o755))
	h := newHarness(t, install)
	ctx := context.Background()
	first, second := savedPath(install, "ACCOUNT1"), savedPath(install, "ACCOUNT2")

	bare := mcKill(664, "Магмадар", 1764870900)
	detailed := bare
	detailed.At, detailed.By, detailed.Index, detailed.Count, detailed.Resets = 1764870901, "Кексик", 2, 10, 1765335600
	writeSavedKills(t, first, bare)
	writeSavedKills(t, second, detailed)
	h.svc.Sync(ctx)
	require.Equal(t, [][]BossKill{{detailed}}, h.site.killPosts)
	require.Equal(t, detailed.Fingerprint(), h.st.Get().CRLootSent[killKeyPrefix+"k:42:664"])
	newest := int64(0)
	for _, path := range []string{first, second} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		newest = max(newest, info.ModTime().Unix())
	}
	require.Equal(t, newest, h.st.Get().CRLootUploaded["kills"], "the file with the bare record counts as answered too")

	// The account without the details saves again, unchanged: nothing goes up.
	writeSavedKills(t, first, bare)
	h.svc.Sync(ctx)
	require.Len(t, h.site.killPosts, 1)
	info, err := os.Stat(first)
	require.NoError(t, err)
	require.Equal(t, info.ModTime().Unix(), h.st.Get().CRLootUploaded["kills"])
}

// Kills go up in batches of at most 50; a failed request leaves the rest for
// the next pass, and only final answers go into the ledger.
func TestKillsInBatchesAndRetried(t *testing.T) {
	t.Parallel()
	install := testInstall(t)
	h := newHarness(t, install)
	ctx := context.Background()
	var kills []BossKill
	for i := range 120 {
		kills = append(kills, mcKill(int64(1000+i), fmt.Sprintf("Босс%03d", i), int64(1000+i)))
	}
	writeSavedKills(t, savedPath(install, "ACCOUNT1"), kills...)

	h.site.set(func(f *fakeSite) { f.killStatus = http.StatusBadGateway })
	h.svc.Sync(ctx)
	st := h.svc.Status()
	require.Equal(t, StateError, st.State)
	require.Equal(t, "http:502", st.Feature[FeatureLoot].Err)
	require.Len(t, h.site.killPosts, 1, "the first batch failed: the rest waits")
	require.Zero(t, killsInLedger(h))
	require.Zero(t, h.st.Get().CRLootUploaded["kills"])

	// Statuses that are not final are sent again; results without a uid are
	// matched by order.
	h.site.set(func(f *fakeSite) {
		f.killStatus = 0
		f.killVerdict = func(k BossKill) Result {
			if k.Name == "Босс000" {
				return Result{UID: k.UID, Status: "later"}
			}
			return Result{Status: "unchanged"}
		}
	})
	h.svc.Sync(ctx)
	require.Len(t, h.site.killPosts, 4)
	require.Len(t, h.site.killPosts[1], MaxKillsPerRequest)
	require.Len(t, h.site.killPosts[2], MaxKillsPerRequest)
	require.Len(t, h.site.killPosts[3], 20)
	require.Equal(t, "k:42:1000", h.site.killPosts[1][0].UID)
	require.Equal(t, 119, killsInLedger(h))
	require.Equal(t, StateConnected, h.svc.Status().State)
	require.Equal(t, 2, h.site.count(func(f *fakeSite) int { return f.syncCalls }), "unchanged: the answer is not asked again")
	require.Zero(t, h.st.Get().CRLootUploaded["kills"], "one kill of the file has no answer yet")

	h.svc.Sync(ctx)
	require.Len(t, h.site.killPosts, 5)
	require.Len(t, h.site.killPosts[4], 1)
	require.Equal(t, "k:42:1000", h.site.killPosts[4][0].UID)
}

// A site from before boss kills answers 404: that is no error of the sync, the
// kills wait in the file and nothing is recorded for them, and they go up once
// the site has the endpoint.
func TestKillsSiteWithoutEndpoint(t *testing.T) {
	t.Parallel()
	install := testInstall(t)
	h := newHarness(t, install)
	ctx := context.Background()
	writeSavedKills(t, savedPath(install, "ACCOUNT1"), mcKill(664, "Магмадар", 1764870900))
	h.site.set(func(f *fakeSite) { f.noKills = true })

	h.svc.Sync(ctx)
	st := h.svc.Status()
	require.Equal(t, StateConnected, st.State)
	require.Empty(t, st.Feature[FeatureLoot].Err)
	require.Len(t, h.site.killPosts, 1)
	require.Zero(t, killsInLedger(h))
	require.Zero(t, h.st.Get().CRLootUploaded["kills"], "the site has not answered")

	h.svc.Sync(ctx)
	require.Len(t, h.site.killPosts, 2, "tried again on the next pass")
	require.Equal(t, StateConnected, h.svc.Status().State)

	h.site.set(func(f *fakeSite) { f.noKills = false })
	h.svc.Sync(ctx)
	require.Len(t, h.site.killPosts, 3)
	require.Equal(t, 1, killsInLedger(h))
	require.NotZero(t, h.st.Get().CRLootUploaded["kills"])
}

func TestKillsFromRealisticSavedVariables(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("testdata/ChronicleCompanionForever.lua")
	require.NoError(t, err)
	kills, err := KillsFromSavedVariables(src)
	require.NoError(t, err)
	require.Equal(t, []BossKill{
		{UID: "k:42:664", Raid: 42, Instance: 409, Zone: "Огненные Недра", Encounter: 664, Name: "Магмадар", At: 1764870900, By: "Данпиэль",
			Index: 2, Count: 10, Resets: 1765335600},
		{UID: "k:42:671", Raid: 42, Instance: 409, Zone: "Огненные Недра", Encounter: 671, Name: `Мажордом "Экзекутус"`, At: 1764874500,
			By: "Данпиэль"},
	}, kills, "the kills next to the other loot records; those without a Uid or a raid are skipped")

	d, err := decodeSaved(src)
	require.NoError(t, err)
	require.Len(t, d.awards, 3, "the awards next to the kills")
	require.Len(t, d.signups, 3)
}

func TestKillsFromSavedVariablesEdges(t *testing.T) {
	t.Parallel()
	kills, err := KillsFromSavedVariables([]byte(`ChronicleCompanionForeverDB = { loot = { Kills = {
		{ Uid = "k:1:5", Raid = 1, Instance = "409", Zone = 5, Encounter = 5.4, Name = "A", At = 7, By = "B", Index = "2", Count = 10, Resets = 99, Lockout = "1236" },
		{ Uid = "k:2:6", Raid = 2, Encounter = 6, Index = nil },
		{ Raid = 3, Encounter = 7 },
		{ Uid = "k:0:8", Raid = 0, Encounter = 8 },
		{ Uid = "k::9", Encounter = 9 },
		"junk",
	} } }`))
	require.NoError(t, err)
	require.Equal(t, []BossKill{
		{UID: "k:1:5", Raid: 1, Instance: 409, Zone: "5", Encounter: 5, Name: "A", At: 7, By: "B", Index: 2, Count: 10, Resets: 99, Lockout: "1236"},
		{UID: "k:2:6", Raid: 2, Encounter: 6},
	}, kills, "records without a Uid or a raid are skipped")

	kills, err = KillsFromSavedVariables([]byte(`ChronicleCompanionForeverDB = { loot = {} }`))
	require.NoError(t, err)
	require.Empty(t, kills)

	// The JSON of the contract: index, count, resets and lockout only when known.
	full := BossKill{UID: "k:12:3001", Raid: 12, Instance: 2985, Zone: "Курганные глубины", Encounter: 3001, Name: "Босс", At: 1765400000,
		By: "Danpiel", Index: 3, Count: 13, Resets: 1765944000, Lockout: "1236"}
	bare := full
	bare.Index, bare.Count, bare.Resets, bare.Lockout = 0, 0, 0, ""
	body, err := json.Marshal([]BossKill{full, bare})
	require.NoError(t, err)
	require.Equal(t, `[{"uid":"k:12:3001","raid":12,"instance":2985,"zone":"Курганные глубины","encounter":3001,"name":"Босс","at":1765400000,`+
		`"by":"Danpiel","index":3,"count":13,"resets":1765944000,"lockout":"1236"},`+
		`{"uid":"k:12:3001","raid":12,"instance":2985,"zone":"Курганные глубины","encounter":3001,"name":"Босс","at":1765400000,"by":"Danpiel"}]`,
		string(body))

	// Every field is part of the fingerprint.
	for name, change := range map[string]func(*BossKill){
		"uid":       func(k *BossKill) { k.UID = "k:12:3002" },
		"raid":      func(k *BossKill) { k.Raid = 13 },
		"instance":  func(k *BossKill) { k.Instance = 2986 },
		"zone":      func(k *BossKill) { k.Zone = "x" },
		"encounter": func(k *BossKill) { k.Encounter = 3002 },
		"name":      func(k *BossKill) { k.Name = "x" },
		"at":        func(k *BossKill) { k.At++ },
		"by":        func(k *BossKill) { k.By = "x" },
		"index":     func(k *BossKill) { k.Index++ },
		"count":     func(k *BossKill) { k.Count++ },
		"resets":    func(k *BossKill) { k.Resets++ },
		"lockout":   func(k *BossKill) { k.Lockout = "1237" },
	} {
		changed := full
		change(&changed)
		require.NotEqual(t, full.Fingerprint(), changed.Fingerprint(), name)
	}
}

// Of the same uid in several files the record with the most details filled in
// wins, whatever the order the files are read in; of equally complete ones the
// choice is stable too.
func TestMergeKillsPrefersDetails(t *testing.T) {
	t.Parallel()
	bare := mcKill(664, "Магмадар", 100)
	index := bare
	index.Index = 2
	all := bare
	all.Index, all.Count, all.Resets = 2, 10, 1765335600
	other := all
	other.By, other.At = "Кексик", 101
	numbered := all
	numbered.Lockout = "1236"
	for _, c := range []struct {
		a, b BossKill
		want BossKill
	}{
		{bare, all, all},
		{index, all, all},
		{all, numbered, numbered},
		{bare, index, index},
	} {
		for _, files := range []map[string]*savedFile{
			{"a": {kills: []BossKill{c.a}}, "b": {kills: []BossKill{c.b}}},
			{"a": {kills: []BossKill{c.b}}, "b": {kills: []BossKill{c.a}}},
		} {
			require.Equal(t, c.want, mergeSaved(files).kills["k:42:664"])
		}
	}
	one := mergeSaved(map[string]*savedFile{"a": {kills: []BossKill{all}}, "b": {kills: []BossKill{other}}}).kills["k:42:664"]
	two := mergeSaved(map[string]*savedFile{"a": {kills: []BossKill{other}}, "b": {kills: []BossKill{all}}}).kills["k:42:664"]
	require.Equal(t, one, two)
}

// uploaded.kills is written into LootSync.lua next to the other upload times,
// is covered by the sha256 line, is 0 with loot switched off, and Lua reads it.
func TestRenderLootSyncKills(t *testing.T) {
	t.Parallel()
	sync := &SyncResponse{Version: 1, Site: "https://cr.danpiel.net", Guild: "Chain Reaction", Generated: 5}
	got, sum := RenderLootSync("https://cr.danpiel.net", sync, AllFeatures(), Uploaded{Kills: 1765400100})
	require.Contains(t, string(got),
		"\tuploaded = { awards = 0, roster = 0, bank = 0, calendar = 0, raids = 0, signups = 0, orders = 0, kills = 1765400100 },\n")
	require.Equal(t, sum, fileSHA(got))
	require.NotEqual(t, lootSha(nil, nil, AllFeatures(), Uploaded{}), sum, "uploaded.kills is covered")

	globals, err := DecodeSavedVariables(withoutAlias(t, got))
	require.NoError(t, err)
	require.Equal(t, 1765400100.0, globals[lootSyncGlobal].(*Table).Get("uploaded").(*Table).Get("kills"))
	path := filepath.Join(t.TempDir(), LootSyncFile)
	require.NoError(t, os.WriteFile(path, got, 0o644))
	runLua(t, "dofile("+luaString(path)+")\n"+`assert(ChronicleLootSync.uploaded.kills == 1765400100)
print("ok")
`)

	off, offSum := RenderLootSync("https://cr.danpiel.net", sync, Features{Roster: true}, Uploaded{Kills: 5})
	require.Contains(t, string(off), "signups = 0, orders = 0, kills = 0 },")
	require.Equal(t, offSum, LootSyncSHA256(nil, nil, Features{Roster: true}, Uploaded{}, Crafts{}, nil))
}

// A kill without a group or a lockout's number keeps the fingerprint of the versions before them:
// the ledger's old answers stay good, and no old kill goes up again.
func TestKillFingerprintWithoutGroup(t *testing.T) {
	t.Parallel()
	k := mcKill(664, "Магмадар", 1764870900)
	require.Equal(t, fingerprint(k.UID, k.Raid, k.Instance, k.Zone, k.Encounter, k.Name, k.At, k.By, k.Index, k.Count, k.Resets), k.Fingerprint())
	with := k
	with.Group = "Тошка:MAGE"
	require.NotEqual(t, k.Fingerprint(), with.Fingerprint())
}
