package crloot

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// gameDataRequest is one POST /api/gamedata as the fake site got it.
type gameDataRequest struct {
	header http.Header
	gz     []byte         // the body as sent
	raw    []byte         // the JSON, unpacked
	body   map[string]any // the JSON, decoded
}

func readGameDataRequest(t *testing.T, r *http.Request) gameDataRequest {
	gz, err := io.ReadAll(r.Body)
	require.NoError(t, err)
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	require.NoError(t, err)
	raw, err := io.ReadAll(zr)
	require.NoError(t, err)
	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))
	return gameDataRequest{header: r.Header.Clone(), gz: gz, raw: raw, body: body}
}

func (f *fakeSite) gameRequestsSent() []gameDataRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]gameDataRequest(nil), f.gameRequests...)
}

// lt is a Lua table for the tests' SavedVariables writer, with string, int and bool keys; la is a Lua list.
type (
	lt map[any]any
	la []any
)

// writeLua serializes v the way WoW writes SavedVariables: a key a line, tab indents, list entries marked
// "-- [n]". reverse writes each table's keys in the other order: WoW's order is not fixed.
func writeLua(b *strings.Builder, v any, depth int, reverse bool) {
	indent := func(n int) { b.WriteString(strings.Repeat("\t", n)) }
	switch x := v.(type) {
	case lt:
		keys := make([]any, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			less := fmt.Sprintf("%T%v", keys[i], keys[i]) < fmt.Sprintf("%T%v", keys[j], keys[j])
			return less != reverse
		})
		b.WriteString("{\n")
		for _, k := range keys {
			indent(depth + 1)
			switch kk := k.(type) {
			case string:
				fmt.Fprintf(b, "[%s] = ", luaString(kk))
			default:
				fmt.Fprintf(b, "[%v] = ", kk)
			}
			writeLua(b, x[k], depth+1, reverse)
			b.WriteString(",\n")
		}
		indent(depth)
		b.WriteString("}")
	case la:
		b.WriteString("{\n")
		for i, e := range x {
			indent(depth + 1)
			writeLua(b, e, depth+1, reverse)
			fmt.Fprintf(b, ", -- [%d]\n", i+1)
		}
		indent(depth)
		b.WriteString("}")
	case string:
		b.WriteString(luaString(x))
	case float64:
		b.WriteString(strconv.FormatFloat(x, 'f', -1, 64))
	default:
		fmt.Fprintf(b, "%v", x)
	}
}

// gameDataLua is a SavedVariables file with an empty loot module and the game data gd.
func gameDataLua(gd lt, reverse bool) string {
	var b strings.Builder
	b.WriteString("\nChronicleCompanionForeverDB = {\n\t[\"loot\"] = {\n\t\t[\"Version\"] = 1,\n\t\t[\"Awards\"] = {\n\t\t},\n\t},\n}\n")
	b.WriteString(gameDataGlobal + " = ")
	writeLua(&b, gd, 0, reverse)
	b.WriteString("\n")
	return b.String()
}

func writeSavedGame(t *testing.T, path string, gd lt) {
	t.Helper()
	writeFileLater(t, path, gameDataLua(gd, false))
}

// gameSample is a bucket as the addon saves it (docs/cr-gamedata.md), recorded on build; windows sets the loot
// source's count, so a test can change the bucket.
func gameSample(build string, windows int) lt {
	return lt{
		"build": build, "interface": 16001, "locale": "ruRU", "realm": "Thunderstrike", "region": 3, "portal": "eu", "project": 14,
		"first": 1797400000, "last": 1797460000 + windows,
		"loot": lt{
			"sources": lt{
				"npc:1234": lt{
					"windows": windows, "coins": 4, "copper": 512, "first": 1797400000, "last": 1797460000,
					"items": lt{2589: lt{"drops": 3, "quantity": 4}, 2592: lt{"drops": 1, "quantity": 1}},
					"positions": la{
						lt{"instance": 0, "uiMap": 1429, "mapX": 0.4512, "mapY": 0.6021, "worldX": -9100.5, "worldY": 210.2, "n": 3},
						lt{"instance": 0, "mapX": 0.4601, "mapY": 0.6113, "n": 1},
					},
				},
			},
			"kills": lt{"npc:1234": lt{"deaths": 6, "empty": 1, "unknown": 0, "levels": lt{5: 4, 6: 2}}},
		},
		"encounters": lt{663: lt{"name": "Lucifron", "map": 409, "pulls": 2, "kills": 1, "difficulties": lt{9: 2}, "bosses": la{12118, 12119}}},
		"recipes": lt{2149: lt{"name": "Handstitched Leather Boots", "made": lt{"min": 1, "max": 1},
			"reagentVariants": lt{"2318x2,2320x1": 3}, "difficulty": lt{15: lt{"optimal": 2}}, "learned": lt{true: 3}, "seen": 3}},
		"vendors": lt{},
	}
}

// A Lua table becomes JSON: lists as arrays, everything else as objects with string keys in a fixed order.
func TestGameDataLuaToJSON(t *testing.T) {
	t.Parallel()
	globals, err := DecodeSavedVariables([]byte(`X = {
	["b"] = 1,
	["a"] = { 10, 20, { ["x"] = 1.5 } },
	[2589] = { ["drops"] = 3 },
	[10] = "ten",
	[2] = "two",
	[true] = 3,
	[false] = 1,
	["empty"] = {},
	["sparse"] = { [1] = "a", [3] = "c" },
	["mixed"] = { "one", "two", ["n"] = 2 },
	["neg"] = -0.25,
	["big"] = 1797400000,
	["tiny"] = 1e-7,
	["huge"] = math.huge,
	["text"] = "Line \"one\"\n\tтаб \\ \1",
	["bad"] = "\255x",
	["nested"] = { { 1, 2 }, { 3, { 4 } } },
	["holes"] = { 1, nil, 3 },
}`))
	require.NoError(t, err)
	got := string(appendLuaJSON(nil, globals["X"]))
	require.Equal(t, `{"2":"two","10":"ten","2589":{"drops":3},"false":1,"true":3,"a":[10,20,{"x":1.5}],"b":1,"bad":"\ufffdx",`+
		`"big":1797400000,"empty":{},"holes":{"1":1,"3":3},"huge":null,"mixed":{"1":"one","2":"two","n":2},"neg":-0.25,`+
		`"nested":[[1,2],[3,[4]]],"sparse":{"1":"a","3":"c"},"text":"Line \"one\"\n\tтаб \\ \u0001","tiny":1e-7}`, got)
	require.True(t, json.Valid([]byte(got)))
	var back map[string]any
	require.NoError(t, json.Unmarshal([]byte(got), &back))
	require.Equal(t, "Line \"one\"\n\tтаб \\ \x01", back["text"])
	require.Equal(t, 1e-7, back["tiny"])
}

// A bucket's body has the contract's shape; buckets the install's version does not allow, or with nothing in them,
// stay home; the same data written in another key order is the same body.
func TestGameDataBuckets(t *testing.T) {
	t.Parallel()
	in := gameInstall{dir: "X", version: "1.60.1.71542", addon: "1.15.0"}
	empty := gameSample("1.60.1.71542", 1)
	empty["realm"] = "Other"
	for _, k := range []string{"loot", "encounters", "recipes"} {
		empty[k] = lt{}
	}
	wrongInterface := gameSample("1.60.1.71542", 1)
	wrongInterface["interface"] = 110007
	wrongInterface["realm"] = "Retail"
	gd := lt{"format": 1, "buckets": la{
		gameSample("1.60.1.71542", 5),
		gameSample("1.59.0.70000", 2),
		gameSample("1.61.0.72000", 1), // newer than the install
		gameSample("0.9.0.1", 1),      // another major version
		gameSample("1.60.1", 1),       // not a build
		wrongInterface,
		empty,
	}}
	decode := func(reverse bool) *Table {
		globals, err := DecodeSavedVariables([]byte(gameDataLua(gd, reverse)))
		require.NoError(t, err)
		return globals[gameDataGlobal].(*Table)
	}
	buckets, skipped := gameBuckets(decode(false), in, "acc", nil)
	require.Len(t, buckets, 2)
	require.Equal(t, []gameSkip{
		{"1.61.0.72000", "ruRU", "Thunderstrike", "the bucket's build is newer than the install's version"},
		{"0.9.0.1", "ruRU", "Thunderstrike", "the bucket is of another major version than the install"},
		{"1.60.1", "ruRU", "Thunderstrike", "the bucket's build is not a version like 1.60.1.71542"},
		{"1.60.1.71542", "ruRU", "Retail", "the bucket's interface is not WoW Forever's"},
	}, skipped)

	b := buckets[0]
	require.Equal(t, "gamedata:acc|1.60.1.71542|ruRU|Thunderstrike|eu", b.key)
	require.Equal(t, "gamedata:acc|1.59.0.70000|ruRU|Thunderstrike|eu", buckets[1].key)
	zr, err := gzip.NewReader(bytes.NewReader(b.gz))
	require.NoError(t, err)
	raw, err := io.ReadAll(zr)
	require.NoError(t, err)
	sum := sha256.Sum256(raw)
	require.Equal(t, hex.EncodeToString(sum[:]), b.sha, "the hash of the JSON as sent")
	require.Equal(t, len(raw), b.size)
	require.True(t, strings.HasPrefix(string(raw), `{"format":1,"account":"acc","install":{"product":"wowf","version":"1.60.1.71542"},"addon":"1.15.0",`+
		`"bucket":{"build":"1.60.1.71542","first":1797400000,"interface":16001,"last":1797460005,"locale":"ruRU","portal":"eu","project":14,`+
		`"realm":"Thunderstrike","region":3},"datasets":{"encounters":{"663":{"bosses":[12118,12119],`), string(raw))

	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))
	datasets := body["datasets"].(map[string]any)
	require.Equal(t, []string{"encounters", "loot", "recipes", "vendors"}, sortedKeys(datasets))
	require.Equal(t, map[string]any{}, datasets["vendors"])
	source := datasets["loot"].(map[string]any)["sources"].(map[string]any)["npc:1234"].(map[string]any)
	require.Equal(t, map[string]any{
		"2589": map[string]any{"drops": 3.0, "quantity": 4.0},
		"2592": map[string]any{"drops": 1.0, "quantity": 1.0},
	}, source["items"])
	require.Equal(t, []any{
		map[string]any{"instance": 0.0, "uiMap": 1429.0, "mapX": 0.4512, "mapY": 0.6021, "worldX": -9100.5, "worldY": 210.2, "n": 3.0},
		map[string]any{"instance": 0.0, "mapX": 0.4601, "mapY": 0.6113, "n": 1.0},
	}, source["positions"])
	require.Equal(t, map[string]any{"5": 4.0, "6": 2.0},
		datasets["loot"].(map[string]any)["kills"].(map[string]any)["npc:1234"].(map[string]any)["levels"])
	recipe := datasets["recipes"].(map[string]any)["2149"].(map[string]any)
	require.Equal(t, map[string]any{"true": 3.0}, recipe["learned"])
	require.Equal(t, map[string]any{"15": map[string]any{"optimal": 2.0}}, recipe["difficulty"])

	// The file's key order does not matter; an unchanged bucket keeps its gzipped copy.
	again, _ := gameBuckets(decode(true), in, "acc", buckets)
	require.Equal(t, b.sha, again[0].sha)
	require.Same(t, &b.gz[0], &again[0].gz[0])
	// Another addon version is another body.
	in.addon = "1.16.0"
	other, _ := gameBuckets(decode(false), in, "acc", buckets)
	require.NotEqual(t, b.sha, other[0].sha)

	// Without a format nothing goes.
	delete(gd, "format")
	none, skipped := gameBuckets(decode(false), in, "acc", nil)
	require.Empty(t, none)
	require.Len(t, skipped, len(gd["buckets"].(la)))
}

func TestGameAccount(t *testing.T) {
	t.Parallel()
	a := gameAccount(filepath.Join("E:", "World of Warcraft", "_forever_"), "ACCOUNT1")
	id := filepath.Join("E:", "World of Warcraft", "_forever_") + "|ACCOUNT1"
	if runtime.GOOS == "windows" {
		id = strings.ToLower(id)
		require.Equal(t, a, gameAccount(filepath.Join("e:", "world of warcraft", "_Forever_"), "account1"), "one contributor however the folder is typed")
	}
	sum := sha256.Sum256([]byte(id))
	require.Equal(t, hex.EncodeToString(sum[:8]), a)
	require.NotEqual(t, a, gameAccount(filepath.Join("E:", "World of Warcraft", "_forever_"), "ACCOUNT2"))
	require.Equal(t, a, gameAccountOf(filepath.Join("E:", "World of Warcraft", "_forever_"),
		filepath.Join("E:", "World of Warcraft", "_forever_", "WTF", "Account", "ACCOUNT1", "SavedVariables", SavedVariablesFile)))
}

// foreverTestInstall is testInstall made WoW Forever's: .flavor.info names wowf, .build.info has its version, and
// the addon's toc its version.
func foreverTestInstall(t *testing.T, version string) string {
	t.Helper()
	dir := testInstall(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".flavor.info"), []byte("Product Flavor!STRING:0\nwowf\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".build.info"),
		[]byte("Branch!STRING:0|Active!DEC:1|Version!STRING:0|Product!STRING:0\neu|1|"+version+"|wowf\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Interface", "AddOns", AddonFolder, AddonFolder+".toc"),
		[]byte("## Interface: 16001\n## Version: 1.15.0\n"), 0o644))
	return dir
}

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// serviceAt is a Service like the harness's on another clock.
func (h *harness) serviceAt(now func() time.Time) *Service {
	return New(Config{
		Server: h.site.srv.URL, Keychain: h.keys.keychain(), Ledger: StoreLedger{Store: h.st},
		Installs: func() []string { return h.installs }, Notify: h.notes.notify,
		Features: func() Features { h.mu.Lock(); defer h.mu.Unlock(); return h.features },
		Now:      now, Version: "0.40.0",
	})
}

func gameStored(records int) func(map[string]any) (int, any) {
	return func(map[string]any) (int, any) {
		return http.StatusOK, map[string]any{"status": "stored", "records": records, "dropped": 0}
	}
}

// Each bucket goes up whole, gzipped, with the Sidekick's token; again only once it changed, and then not before ten
// minutes have passed since the last upload, also after a restart.
func TestSyncGameData(t *testing.T) {
	t.Parallel()
	install := foreverTestInstall(t, "1.60.1.71542")
	h := newHarness(t, install)
	clock := &testClock{t: testNow}
	h.svc = h.serviceAt(clock.now)
	h.site.set(func(f *fakeSite) { f.gameAnswer = gameStored(3) })
	ctx := context.Background()
	path := savedPath(install, "ACCOUNT1")
	key := "gamedata:" + gameAccount(install, "ACCOUNT1") + "|1.60.1.71542|ruRU|Thunderstrike|eu"
	writeSavedGame(t, path, lt{"format": 1, "buckets": la{gameSample("1.60.1.71542", 5), gameSample("1.61.0.72000", 1)}})

	h.svc.Sync(ctx)
	reqs := h.site.gameRequestsSent()
	require.Len(t, reqs, 1, "the bucket newer than the install stays home")
	req := reqs[0]
	require.Equal(t, "gzip", req.header.Get("Content-Encoding"))
	require.Equal(t, "application/json", req.header.Get("Content-Type"))
	require.Equal(t, "Bearer crs_test", req.header.Get("Authorization"))
	require.Contains(t, req.header.Get("User-Agent"), "ChronicleSidekick/0.40.0 (")
	require.Contains(t, req.header.Get("User-Agent"), ") ChainReactionCompanion/1.15.0")
	require.Equal(t, 1.0, req.body["format"])
	require.Equal(t, gameAccount(install, "ACCOUNT1"), req.body["account"])
	require.Equal(t, map[string]any{"product": "wowf", "version": "1.60.1.71542"}, req.body["install"])
	require.Equal(t, "1.15.0", req.body["addon"])
	require.Equal(t, map[string]any{"build": "1.60.1.71542", "interface": 16001.0, "locale": "ruRU", "realm": "Thunderstrike", "region": 3.0,
		"portal": "eu", "project": 14.0, "first": 1797400000.0, "last": 1797460005.0}, req.body["bucket"])
	require.Equal(t, []string{"encounters", "loot", "recipes", "vendors"}, sortedKeys(req.body["datasets"].(map[string]any)))
	sum := sha256.Sum256(req.raw)
	require.Equal(t, hex.EncodeToString(sum[:])+" "+strconv.FormatInt(testNow.Unix(), 10), h.st.Get().CRLootSent[key])
	require.Equal(t, FeatureStatus{At: testNow, Count: 3, Note: NoteGameDataUploaded}, h.svc.Status().Feature[FeatureGameData])
	st := h.svc.Status()
	require.Equal(t, StateConnected, st.State)
	require.Empty(t, st.Message)

	// Unchanged: nothing goes, and the awards' upload leaves the bucket's ledger entry alone.
	clock.add(time.Hour)
	h.svc.Sync(ctx)
	require.Len(t, h.site.gameRequestsSent(), 1)
	require.Contains(t, h.st.Get().CRLootSent, key)

	// Changed: not before ten minutes after the last upload.
	writeSavedGame(t, path, lt{"format": 1, "buckets": la{gameSample("1.60.1.71542", 6)}})
	h.svc.Sync(ctx)
	require.Len(t, h.site.gameRequestsSent(), 2, "an hour since the last upload")
	writeSavedGame(t, path, lt{"format": 1, "buckets": la{gameSample("1.60.1.71542", 7)}})
	clock.add(9 * time.Minute)
	h.svc.Sync(ctx)
	require.Len(t, h.site.gameRequestsSent(), 2, "nine minutes after the last upload")
	clock.add(time.Minute)
	h.svc.Sync(ctx)
	reqs = h.site.gameRequestsSent()
	require.Len(t, reqs, 3)
	require.Equal(t, 1797460007.0, reqs[2].body["bucket"].(map[string]any)["last"])

	// A restart remembers what the site has and when it got it.
	h.site.set(func(f *fakeSite) { f.gameAnswer = gameStored(4) })
	restarted := h.serviceAt(clock.now)
	restarted.Sync(ctx)
	require.Len(t, h.site.gameRequestsSent(), 3)
	writeSavedGame(t, path, lt{"format": 1, "buckets": la{gameSample("1.60.1.71542", 8)}})
	clock.add(5 * time.Minute)
	restarted.Sync(ctx)
	require.Len(t, h.site.gameRequestsSent(), 3, "five minutes after the upload before the restart")
	clock.add(5 * time.Minute)
	restarted.Sync(ctx)
	require.Len(t, h.site.gameRequestsSent(), 4)
	require.Equal(t, FeatureStatus{At: clock.now(), Count: 4, Note: NoteGameDataUploaded}, restarted.Status().Feature[FeatureGameData])

	// A bucket the addon dropped leaves the ledger.
	writeSavedGame(t, path, lt{"format": 1, "buckets": la{}})
	restarted.Sync(ctx)
	require.NotContains(t, h.st.Get().CRLootSent, key)
}

// Only WoW Forever's installs send game data (gate 2 of docs/cr-gamedata.md), and only while the switch is on.
func TestSyncGameDataOnlyFromWoWForever(t *testing.T) {
	t.Parallel()
	gd := lt{"format": 1, "buckets": la{gameSample("1.60.1.71542", 5)}}
	plain := testInstall(t) // no .flavor.info: not known to be WoW Forever
	retail := foreverTestInstall(t, "1.60.1.71542")
	require.NoError(t, os.WriteFile(filepath.Join(retail, ".flavor.info"), []byte("Product Flavor!STRING:0\nwow\n"), 0o644))
	noVersion := foreverTestInstall(t, "1.60.1.71542")
	require.NoError(t, os.Remove(filepath.Join(noVersion, ".build.info")))
	older := foreverTestInstall(t, "1.59.0.70000") // the game was downgraded: the newer bucket stays home
	forever := foreverTestInstall(t, "1.60.1.71542")
	for _, dir := range []string{plain, retail, noVersion, older} {
		writeSavedGame(t, savedPath(dir, "ACCOUNT1"), gd)
	}
	writeSavedGame(t, savedPath(forever, "ACCOUNT1"), lt{"format": 1, "buckets": la{gameSample("1.59.0.70000", 5), gameSample("2.0.0.80000", 5)}})
	h := newHarness(t, plain, retail, noVersion, older, forever)
	h.site.set(func(f *fakeSite) { f.gameAnswer = gameStored(3) })
	ctx := context.Background()

	h.svc.Sync(ctx)
	reqs := h.site.gameRequestsSent()
	require.Len(t, reqs, 1)
	require.Equal(t, gameAccount(forever, "ACCOUNT1"), reqs[0].body["account"])
	require.Equal(t, "1.59.0.70000", reqs[0].body["bucket"].(map[string]any)["build"])

	// Switched off: the addon is told, and nothing goes.
	h.installs = []string{forever}
	h.setFeatures(Features{Loot: true})
	writeSavedGame(t, savedPath(forever, "ACCOUNT1"), gd)
	h.svc.Sync(ctx)
	require.Len(t, h.site.gameRequestsSent(), 1)
	text, err := os.ReadFile(LootSyncPath(forever))
	require.NoError(t, err)
	require.Contains(t, string(text), "events = false, gamedata = false },")
}

// The site's answers: 404 (no game data API yet) is asked again an hour later and is no error; a bucket refused
// (422) or too large (413) goes again once it changed; another failure shows and waits ten minutes.
func TestSyncGameDataAnswers(t *testing.T) {
	t.Parallel()
	install := foreverTestInstall(t, "1.60.1.71542")
	h := newHarness(t, install)
	clock := &testClock{t: testNow}
	h.svc = h.serviceAt(clock.now)
	ctx := context.Background()
	path := savedPath(install, "ACCOUNT1")
	key := "gamedata:" + gameAccount(install, "ACCOUNT1") + "|1.60.1.71542|ruRU|Thunderstrike|eu"
	sent := func() int { return len(h.site.gameRequestsSent()) }
	writeSavedGame(t, path, lt{"format": 1, "buckets": la{gameSample("1.60.1.71542", 5), gameSample("1.59.0.70000", 5)}})

	// A site from before game data: one try a pass at most, not even a feature error.
	h.svc.Sync(ctx)
	require.Equal(t, 1, sent(), "the first 404 ends the upload")
	st := h.svc.Status()
	require.Equal(t, StateConnected, st.State)
	require.Empty(t, st.Message)
	require.Empty(t, st.Feature[FeatureGameData])
	clock.add(59 * time.Minute)
	h.svc.Sync(ctx)
	require.Equal(t, 1, sent())
	clock.add(time.Minute)
	h.svc.Sync(ctx)
	require.Equal(t, 2, sent())
	require.NotContains(t, h.st.Get().CRLootSent, key)

	// Refused: the ledger takes it, so it waits until it changes.
	h.site.set(func(f *fakeSite) {
		f.gameAnswer = func(body map[string]any) (int, any) {
			if body["bucket"].(map[string]any)["build"] == "1.59.0.70000" {
				return http.StatusRequestEntityTooLarge, map[string]any{"error": "too_large"}
			}
			return http.StatusUnprocessableEntity, map[string]any{"error": "rejected", "reason": "the realm is not WoW Forever's"}
		}
	})
	clock.add(time.Hour)
	h.svc.Sync(ctx)
	require.Equal(t, 4, sent(), "both buckets")
	require.Contains(t, h.st.Get().CRLootSent, key)
	require.Empty(t, h.svc.Status().Feature[FeatureGameData].Err)
	clock.add(time.Hour)
	h.svc.Sync(ctx)
	require.Equal(t, 4, sent(), "refused and unchanged")

	// Another failure shows on the feature, ends the pass's uploads and waits ten minutes.
	h.site.set(func(f *fakeSite) {
		f.gameAnswer = func(map[string]any) (int, any) { return http.StatusBadGateway, map[string]any{"error": "boom"} }
	})
	writeSavedGame(t, path, lt{"format": 1, "buckets": la{gameSample("1.60.1.71542", 6), gameSample("1.59.0.70000", 6)}})
	h.svc.Sync(ctx)
	require.Equal(t, 5, sent())
	st = h.svc.Status()
	require.Equal(t, "http:502", st.Feature[FeatureGameData].Err)
	require.Equal(t, StateConnected, st.State, "the guild sync itself went fine")
	clock.add(time.Minute)
	h.svc.Sync(ctx)
	require.Equal(t, 6, sent(), "the other bucket's turn")
	clock.add(10 * time.Minute)
	h.site.set(func(f *fakeSite) { f.gameAnswer = gameStored(2) })
	h.svc.Sync(ctx)
	require.Equal(t, 8, sent())
	require.Equal(t, FeatureStatus{At: clock.now(), Count: 4, Note: NoteGameDataUploaded}, h.svc.Status().Feature[FeatureGameData])

	// A revoked sign-in ends the pass as everywhere.
	h.site.set(func(f *fakeSite) {
		f.gameAnswer = func(map[string]any) (int, any) { return http.StatusForbidden, map[string]any{"error": "forbidden"} }
	})
	writeSavedGame(t, path, lt{"format": 1, "buckets": la{gameSample("1.60.1.71542", 7)}})
	clock.add(time.Hour)
	h.svc.Sync(ctx)
	require.Equal(t, StateNotOfficer, h.svc.Status().State)
}

// largeGameData is a SavedVariables file of about size bytes in WoW's layout: one bucket of loot sources, creatures
// and items, the shape of a long season of play.
func largeGameData(size int) []byte {
	var b strings.Builder
	b.Grow(size + 1<<20)
	b.WriteString("\nChronicleCompanionForeverDB = {\n\t[\"loot\"] = {\n\t\t[\"Version\"] = 1,\n\t\t[\"Awards\"] = {\n\t\t},\n\t},\n}\n")
	b.WriteString("ChainReactionCompanionGameData = {\n\t[\"format\"] = 1,\n\t[\"buckets\"] = {\n\t\t{\n")
	b.WriteString("\t\t\t[\"build\"] = \"1.60.1.71542\",\n\t\t\t[\"interface\"] = 16001,\n\t\t\t[\"locale\"] = \"ruRU\",\n")
	b.WriteString("\t\t\t[\"realm\"] = \"Thunderstrike\",\n\t\t\t[\"region\"] = 3,\n\t\t\t[\"portal\"] = \"eu\",\n")
	b.WriteString("\t\t\t[\"first\"] = 1797400000,\n\t\t\t[\"last\"] = 1797460000,\n")
	third := size / 3
	b.WriteString("\t\t\t[\"loot\"] = {\n\t\t\t\t[\"sources\"] = {\n")
	for i := 0; b.Len() < third; i++ {
		fmt.Fprintf(&b, "\t\t\t\t\t[\"npc:%d\"] = {\n\t\t\t\t\t\t[\"windows\"] = %d,\n\t\t\t\t\t\t[\"items\"] = {\n", 1000+i, 1+i%40)
		for j := 0; j < 5; j++ {
			fmt.Fprintf(&b, "\t\t\t\t\t\t\t[%d] = {\n\t\t\t\t\t\t\t\t[\"drops\"] = %d,\n\t\t\t\t\t\t\t\t[\"quantity\"] = %d,\n\t\t\t\t\t\t\t},\n", 2000+i*7+j, 1+j, 2+j)
		}
		b.WriteString("\t\t\t\t\t\t},\n\t\t\t\t\t\t[\"positions\"] = {\n")
		for j := 0; j < 3; j++ {
			fmt.Fprintf(&b, "\t\t\t\t\t\t\t{\n\t\t\t\t\t\t\t\t[\"uiMap\"] = 1429,\n\t\t\t\t\t\t\t\t[\"mapX\"] = 0.%04d,\n\t\t\t\t\t\t\t\t[\"mapY\"] = 0.%04d,\n"+
				"\t\t\t\t\t\t\t\t[\"worldX\"] = -%d.5,\n\t\t\t\t\t\t\t\t[\"worldY\"] = %d.2,\n\t\t\t\t\t\t\t\t[\"n\"] = %d,\n\t\t\t\t\t\t\t}, -- [%d]\n",
				(i*13+j)%10000, (i*17+j)%10000, i%9000, i%7000, 1+j, j+1)
		}
		fmt.Fprintf(&b, "\t\t\t\t\t\t},\n\t\t\t\t\t\t[\"first\"] = %d,\n\t\t\t\t\t\t[\"last\"] = %d,\n\t\t\t\t\t},\n", 1797400000+i, 1797460000+i)
	}
	b.WriteString("\t\t\t\t},\n\t\t\t},\n\t\t\t[\"creatures\"] = {\n")
	for i := 0; b.Len() < 2*third; i++ {
		fmt.Fprintf(&b, "\t\t\t\t[%d] = {\n\t\t\t\t\t[\"name\"] = \"Существо %d\",\n\t\t\t\t\t[\"seen\"] = %d,\n\t\t\t\t\t[\"levels\"] = {\n"+
			"\t\t\t\t\t\t[%d] = %d,\n\t\t\t\t\t\t[%d] = %d,\n\t\t\t\t\t},\n\t\t\t\t\t[\"classifications\"] = {\n\t\t\t\t\t\t[\"normal\"] = %d,\n\t\t\t\t\t},\n"+
			"\t\t\t\t\t[\"reactions\"] = {\n\t\t\t\t\t\t[\"Alliance\"] = {\n\t\t\t\t\t\t\t[2] = %d,\n\t\t\t\t\t\t},\n\t\t\t\t\t},\n\t\t\t\t},\n",
			3000+i, i, 1+i%50, 10+i%50, 1+i%5, 11+i%50, 1+i%3, 1+i%50, 1+i%50)
	}
	b.WriteString("\t\t\t},\n\t\t\t[\"items\"] = {\n")
	for i := 0; b.Len() < size; i++ {
		fmt.Fprintf(&b, "\t\t\t\t[%d] = {\n\t\t\t\t\t[\"name\"] = \"Предмет \\\"%d\\\"\",\n\t\t\t\t\t[\"quality\"] = %d,\n\t\t\t\t\t[\"itemLevel\"] = %d,\n"+
			"\t\t\t\t\t[\"classId\"] = %d,\n\t\t\t\t\t[\"subclassId\"] = %d,\n\t\t\t\t\t[\"equipLoc\"] = \"INVTYPE_CHEST\",\n\t\t\t\t\t[\"sellPrice\"] = %d,\n"+
			"\t\t\t\t\t[\"seen\"] = %d,\n\t\t\t\t},\n", 10000+i, i, i%6, 1+i%80, i%16, i%10, i*13, 1+i%9)
	}
	b.WriteString("\t\t\t},\n\t\t},\n\t},\n}\n")
	return []byte(b.String())
}

// A 20 MB SavedVariables file parses and becomes a request in reasonable time and memory.
func TestGameDataLargeSavedVariables(t *testing.T) {
	if testing.Short() {
		t.Skip("a 20 MB file")
	}
	src := largeGameData(20 << 20)
	var before, decoded, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	d, err := decodeSaved(src)
	require.NoError(t, err)
	parsed := time.Since(start)
	runtime.GC()
	runtime.ReadMemStats(&decoded) // the decoded file is live
	start = time.Now()
	buckets, skipped := gameBuckets(d.gameData, gameInstall{dir: "X", version: "1.60.1.71542"}, "acc", nil)
	converted := time.Since(start)
	runtime.ReadMemStats(&after)
	require.Empty(t, skipped)
	require.Len(t, buckets, 1)
	require.NotEmpty(t, buckets[0].gz)
	live := int64(decoded.HeapAlloc) - int64(before.HeapAlloc)
	t.Logf("%d MB of Lua: parsed in %v (%d MB live), the request made in %v (%d MB of JSON, %d KB gzipped), %d MB allocated in all",
		len(src)>>20, parsed.Round(time.Millisecond), live>>20, converted.Round(time.Millisecond), buckets[0].size>>20, len(buckets[0].gz)>>10,
		(after.TotalAlloc-before.TotalAlloc)>>20)
	require.Less(t, parsed+converted, time.Minute, "far slower than it should be")
	require.Less(t, live, int64(12*len(src)), "the decoded file takes far more memory than it should")
	runtime.KeepAlive(d)

	zr, err := gzip.NewReader(bytes.NewReader(buckets[0].gz))
	require.NoError(t, err)
	var body struct {
		Datasets map[string]map[string]json.RawMessage `json:"datasets"`
	}
	require.NoError(t, json.NewDecoder(zr).Decode(&body))
	require.Greater(t, len(body.Datasets["creatures"]), 10000)
	require.Greater(t, len(body.Datasets["items"]), 10000)
}

func BenchmarkGameDataDecode(b *testing.B) {
	src := largeGameData(5 << 20)
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		d, err := decodeSaved(src)
		if err != nil {
			b.Fatal(err)
		}
		if buckets, _ := gameBuckets(d.gameData, gameInstall{dir: "X", version: "1.60.1.71542"}, "acc", nil); len(buckets) != 1 {
			b.Fatal("no bucket")
		}
	}
}

// A member's Sidekick (not an officer): the raids and reserves into the game and its game data to the site, nothing
// of the officers' uploads (awards, the guild's roster, bank and calendar), and the addon told not to record the
// guild's data. Out of the guild altogether: nothing at all.
func TestSyncMember(t *testing.T) {
	t.Parallel()
	install := foreverTestInstall(t, "1.60.1.71542")
	h := newHarness(t, install)
	h.site.set(func(f *fakeSite) { f.officer, f.member, f.gameAnswer = false, true, gameStored(3) })
	ctx := context.Background()
	path := savedPath(install, "ACCOUNT1")
	writeSavedGame(t, path, lt{"format": 1, "buckets": la{gameSample("1.60.1.71542", 5)}})

	h.svc.Sync(ctx)
	st := h.svc.Status()
	require.Equal(t, StateConnected, st.State)
	require.True(t, st.Member)
	h.site.mu.Lock()
	require.Positive(t, h.site.syncCalls, "the raids and reserves are read")
	require.Empty(t, h.site.rosterPosts)
	require.Empty(t, h.site.bankPosts)
	require.Empty(t, h.site.calPosts)
	h.site.mu.Unlock()
	require.Empty(t, h.site.postedUIDs(), "no awards from a member")
	require.Len(t, h.site.gameRequestsSent(), 1, "a member's game data goes up")
	text, err := os.ReadFile(LootSyncPath(install))
	require.NoError(t, err)
	require.Contains(t, string(text), "features = { loot = true, roster = false, bank = false, calendar = false, events = true, gamedata = true },")

	// Left the guild: the site says neither officer nor member, and nothing goes.
	h.site.set(func(f *fakeSite) { f.member = false })
	writeSavedGame(t, path, lt{"format": 1, "buckets": la{gameSample("1.60.1.71542", 6)}})
	h.svc.Sync(ctx)
	require.Equal(t, StateNotOfficer, h.svc.Status().State)
	require.False(t, h.svc.Status().Member)
	require.Len(t, h.site.gameRequestsSent(), 1)
}
