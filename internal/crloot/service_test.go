package crloot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Danpiel/cr-sidekick/internal/store"
)

// fakeSite is cr.danpiel.net for one test.
type fakeSite struct {
	t   *testing.T
	srv *httptest.Server

	mu          sync.Mutex
	officer     bool
	member      bool // a member who is not an officer (Me.Member)
	syncStatus  int  // 0 means 200
	awardStatus int  // 0 means 200
	sync        SyncResponse
	etag        string
	syncCalls   int
	conditional int // sync requests that carried the current ETag
	meCalls     int
	revokes     int
	posts       [][]Award
	verdict     func(Award) Result

	// The guild API. Requests of another guild than guild get 422 wrong_guild.
	guild        string
	guildStatus  int // 0 means 200
	rosterPosts  []rosterRequest
	bankPosts    []bankRequest
	calPosts     []calendarRequest
	rawBodies    map[string][]map[string]any // by path, as sent
	bankTabs     string                      // the bank answer's "tabs"
	calStatus    string                      // the calendar answer's "status"
	guildVerdict func(uid string) Result

	// The raid edits: what was posted, as sent and decoded, and the answer
	// to each (it may change the site's raids, under mu).
	raidPosts   [][]RaidEdit
	raidRaw     []map[string]any
	raidStatus  int // 0 means 200
	raidVerdict func(RaidEdit) Result

	// The signups taken in game, likewise.
	signupPosts   [][]GameSignup
	signupRaw     []map[string]any
	signupStatus  int // 0 means 200
	signupVerdict func(GameSignup) signupResult

	// The craft orders taken in game, likewise; noOrders makes the site one from
	// before them (404).
	orderPosts   [][]GameOrder
	orderRaw     []map[string]any
	orderStatus  int // 0 means 200
	orderVerdict func(GameOrder) orderResult
	noOrders     bool

	// The boss kills seen in game, likewise; noKills makes the site one from
	// before them (404).
	killPosts   [][]BossKill
	killRaw     []map[string]any
	killStatus  int // 0 means 200
	killVerdict func(BossKill) Result
	noKills     bool

	// The game data upload (gamedata_test.go): every request as it came, and
	// the answer; without gameAnswer the site is one from before game data
	// (404).
	gameRequests []gameDataRequest
	gameAnswer   func(body map[string]any) (int, any)
}

func newFakeSite(t *testing.T) *fakeSite {
	f := &fakeSite{t: t, officer: true, etag: `"v1"`, guild: "Chain Reaction", bankTabs: "updated", calStatus: "updated",
		rawBodies: map[string][]map[string]any{}}
	f.guildVerdict = func(uid string) Result { return Result{UID: uid, Status: "added"} }
	f.sync = SyncResponse{Version: 1, Site: "https://cr.danpiel.net", Guild: "Chain Reaction", Generated: 1764850000,
		Raids: []Raid{{ID: 42, Title: "MC", Zone: 2717, Instance: 409, ZoneName: "Огненные Недра", Starts: 1764870000, Status: "locked", SR: 2,
			Reserves: []Reserve{{Item: 18814, Name: "Тошка", Slug: "тошка-фамилия"}}}}}
	f.verdict = func(a Award) Result { return Result{UID: a.UID, Status: "added", Raid: a.Raid} }
	mux := http.NewServeMux()
	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer crs_test" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	}
	mux.HandleFunc("GET /api/sidekick/me", auth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.meCalls++
		role := map[bool]string{true: "officer", false: "member"}[f.officer]
		writeJSON(w, http.StatusOK, Me{Name: "Данпиэль", Officer: f.officer, Member: f.member || f.officer, Role: role, Guild: "Chain Reaction"})
	}))
	mux.HandleFunc("POST /api/sidekick/revoke", auth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.revokes++
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("GET /api/loot/sync", auth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.syncCalls++
		if f.syncStatus != 0 {
			writeJSON(w, f.syncStatus, map[string]string{"error": "boom", "message": "status"})
			return
		}
		if r.Header.Get("If-None-Match") == f.etag {
			f.conditional++
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", f.etag)
		writeJSON(w, http.StatusOK, f.sync)
	}))
	mux.HandleFunc("POST /api/loot/awards", auth(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		var body struct {
			Awards []Award `json:"awards"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.LessOrEqual(t, len(body.Awards), MaxAwardsPerRequest)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.posts = append(f.posts, body.Awards)
		if f.awardStatus != 0 {
			writeJSON(w, f.awardStatus, map[string]string{"error": "nope"})
			return
		}
		results := make([]Result, len(body.Awards))
		for i, a := range body.Awards {
			results[i] = f.verdict(a)
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results})
	}))
	// guildPost decodes a guild upload into req and reports whether to answer
	// 200; otherwise it has answered.
	guildPost := func(w http.ResponseWriter, r *http.Request, req any, guild func() string) bool {
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, req))
		var raw map[string]any
		require.NoError(t, json.Unmarshal(body, &raw))
		f.rawBodies[r.URL.Path] = append(f.rawBodies[r.URL.Path], raw)
		switch {
		case f.guildStatus != 0:
			writeJSON(w, f.guildStatus, map[string]string{"error": "nope"})
			return false
		case guild() != f.guild:
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "wrong_guild", "message": "not this site's guild"})
			return false
		}
		return true
	}
	verdicts := func(uids []string) []Result {
		out := make([]Result, len(uids))
		for i, uid := range uids {
			out[i] = f.guildVerdict(uid)
		}
		return out
	}
	mux.HandleFunc("POST /api/guild/roster", auth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var req rosterRequest
		if !guildPost(w, r, &req, func() string { return req.Guild }) {
			return
		}
		require.LessOrEqual(t, len(req.Events), MaxGuildEntriesPerRequest)
		f.rosterPosts = append(f.rosterPosts, req)
		var uids []string
		for _, e := range req.Events {
			uids = append(uids, e.UID)
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": verdicts(uids)})
	}))
	mux.HandleFunc("POST /api/guild/bank", auth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var req bankRequest
		if !guildPost(w, r, &req, func() string { return req.Guild }) {
			return
		}
		require.LessOrEqual(t, len(req.Log), MaxGuildEntriesPerRequest)
		f.bankPosts = append(f.bankPosts, req)
		var uids []string
		for _, e := range req.Log {
			uids = append(uids, e.UID)
		}
		writeJSON(w, http.StatusOK, map[string]any{"tabs": f.bankTabs, "results": verdicts(uids)})
	}))
	mux.HandleFunc("POST /api/guild/calendar", auth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var req calendarRequest
		if !guildPost(w, r, &req, func() string { return req.Guild }) {
			return
		}
		require.LessOrEqual(t, len(req.Events), MaxGuildEntriesPerRequest)
		f.calPosts = append(f.calPosts, req)
		writeJSON(w, http.StatusOK, map[string]any{"status": f.calStatus, "events": len(req.Events)})
	}))
	mux.HandleFunc("POST /api/loot/raids", auth(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var req struct {
			Edits []RaidEdit `json:"edits"`
		}
		require.NoError(t, json.Unmarshal(body, &req))
		require.LessOrEqual(t, len(req.Edits), MaxRaidEditsPerRequest)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(body, &raw))
		f.mu.Lock()
		defer f.mu.Unlock()
		f.raidPosts = append(f.raidPosts, req.Edits)
		f.raidRaw = append(f.raidRaw, raw)
		if f.raidStatus != 0 {
			writeJSON(w, f.raidStatus, map[string]string{"error": "nope"})
			return
		}
		results := make([]Result, len(req.Edits))
		for i, e := range req.Edits {
			results[i] = Result{UID: e.UID, Status: "updated", Raid: e.Raid}
			if f.raidVerdict != nil {
				results[i] = f.raidVerdict(e)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results})
	}))
	mux.HandleFunc("POST /api/loot/signups", auth(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var req struct {
			Signups []GameSignup `json:"signups"`
		}
		require.NoError(t, json.Unmarshal(body, &req))
		require.LessOrEqual(t, len(req.Signups), MaxSignupsPerRequest)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(body, &raw))
		f.mu.Lock()
		defer f.mu.Unlock()
		f.signupPosts = append(f.signupPosts, req.Signups)
		f.signupRaw = append(f.signupRaw, raw)
		if f.signupStatus != 0 {
			writeJSON(w, f.signupStatus, map[string]string{"error": "nope"})
			return
		}
		results := make([]signupResult, len(req.Signups))
		for i, x := range req.Signups {
			results[i] = signupResult{Result: Result{UID: x.UID, Status: "updated", Raid: x.Raid}}
			if f.signupVerdict != nil {
				results[i] = f.signupVerdict(x)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results})
	}))
	mux.HandleFunc("POST /api/loot/orders", auth(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var req struct {
			Orders []GameOrder `json:"orders"`
		}
		require.NoError(t, json.Unmarshal(body, &req))
		require.LessOrEqual(t, len(req.Orders), MaxOrdersPerRequest)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(body, &raw))
		f.mu.Lock()
		defer f.mu.Unlock()
		f.orderPosts = append(f.orderPosts, req.Orders)
		f.orderRaw = append(f.orderRaw, raw)
		if f.noOrders {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
			return
		}
		if f.orderStatus != 0 {
			writeJSON(w, f.orderStatus, map[string]string{"error": "nope"})
			return
		}
		results := make([]orderResult, len(req.Orders))
		for i, o := range req.Orders {
			results[i] = orderResult{Result: Result{UID: o.UID, Status: "created"}, Order: int64(100 + i)}
			if f.orderVerdict != nil {
				results[i] = f.orderVerdict(o)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results})
	}))
	mux.HandleFunc("POST /api/loot/kills", auth(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var req struct {
			Kills []BossKill `json:"kills"`
		}
		require.NoError(t, json.Unmarshal(body, &req))
		require.LessOrEqual(t, len(req.Kills), MaxKillsPerRequest)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(body, &raw))
		f.mu.Lock()
		defer f.mu.Unlock()
		f.killPosts = append(f.killPosts, req.Kills)
		f.killRaw = append(f.killRaw, raw)
		if f.noKills {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
			return
		}
		if f.killStatus != 0 {
			writeJSON(w, f.killStatus, map[string]string{"error": "nope"})
			return
		}
		results := make([]Result, len(req.Kills))
		for i, k := range req.Kills {
			results[i] = Result{UID: k.UID, Status: "added", Raid: k.Raid}
			if f.killVerdict != nil {
				results[i] = f.killVerdict(k)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results})
	}))
	mux.HandleFunc("POST /api/gamedata", auth(func(w http.ResponseWriter, r *http.Request) {
		req := readGameDataRequest(t, r)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.gameRequests = append(f.gameRequests, req)
		if f.gameAnswer == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
			return
		}
		status, answer := f.gameAnswer(req.body)
		writeJSON(w, status, answer)
	}))
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeSite) set(fn func(*fakeSite)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeSite) count(fn func(*fakeSite) int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fn(f)
}

func (f *fakeSite) postedUIDs() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([][]string, len(f.posts))
	for i, batch := range f.posts {
		for _, a := range batch {
			out[i] = append(out[i], a.UID)
		}
	}
	return out
}

type fakeKeychain struct {
	mu      sync.Mutex
	value   string
	deletes int
}

func (k *fakeKeychain) keychain() Keychain {
	return Keychain{
		Load: func() (string, error) { k.mu.Lock(); defer k.mu.Unlock(); return k.value, nil },
		Save: func(v string) error { k.mu.Lock(); defer k.mu.Unlock(); k.value = v; return nil },
		Delete: func() error {
			k.mu.Lock()
			defer k.mu.Unlock()
			k.value = ""
			k.deletes++
			return nil
		},
	}
}

func (k *fakeKeychain) get() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.value
}

type notes struct {
	mu   sync.Mutex
	list []Notice
}

func (n *notes) notify(x Notice) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.list = append(n.list, x)
}

func (n *notes) all() []Notice {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]Notice(nil), n.list...)
}

// testInstall is a WoW Forever folder with the addon and one account.
func testInstall(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "Interface", "AddOns", AddonFolder), 0o755))
	require.NoError(t, os.WriteFile(LootSyncPath(dir), []byte("-- stub\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "WTF", "Account", "ACCOUNT1", "SavedVariables"), 0o755))
	return dir
}

func savedPath(dir, account string) string {
	return filepath.Join(dir, "WTF", "Account", account, "SavedVariables", SavedVariablesFile)
}

// writeSaved writes a SavedVariables file the way WoW serializes it, and moves
// its time forward so the change is seen even on coarse file systems.
func writeSaved(t *testing.T, path string, awards ...Award) {
	t.Helper()
	writeSavedGuild(t, path, nil, awards...)
}

// writeSavedGuild writes awards and, when g is set, the guild table.
func writeSavedGuild(t *testing.T, path string, g *GuildData, awards ...Award) {
	t.Helper()
	var b strings.Builder
	b.WriteString("\nChronicleCompanionForeverDB = {\n[\"collections\"] = {\n[\"last_updated\"] = 1794974316,\n},\n")
	if g != nil {
		writeGuildLua(&b, g)
	}
	b.WriteString("[\"loot\"] = {\n[\"Version\"] = 1,\n[\"Awards\"] = {\n")
	for i, a := range awards {
		fmt.Fprintf(&b, "{\n[\"Uid\"] = %s,\n[\"Raid\"] = %d,\n[\"Zone\"] = %d,\n[\"Item\"] = %d,\n[\"ItemName\"] = %s,\n",
			luaString(a.UID), a.Raid, a.Zone, a.Item, luaString(a.ItemName))
		fmt.Fprintf(&b, "[\"Name\"] = %s,\n[\"Slug\"] = %s,\n[\"Kind\"] = %s,\n[\"Roll\"] = %d,\n[\"At\"] = %d,\n[\"By\"] = %s,\n[\"Changed\"] = %d,\n",
			luaString(a.Name), luaString(a.Slug), luaString(a.Kind), a.Roll, a.At, luaString(a.By), a.Changed)
		if a.Deleted {
			b.WriteString("[\"Deleted\"] = true,\n")
		}
		fmt.Fprintf(&b, "}, -- [%d]\n", i+1)
	}
	b.WriteString("},\n},\n}\n")
	writeFileLater(t, path, b.String())
}

// writeGuildLua serializes ChronicleCompanionForeverDB.guild as WoW does.
func writeGuildLua(b *strings.Builder, g *GuildData) {
	kv := func(key string, value any) {
		switch v := value.(type) {
		case string:
			fmt.Fprintf(b, "[%q] = %s,\n", key, luaString(v))
		default:
			fmt.Fprintf(b, "[%q] = %v,\n", key, v)
		}
	}
	b.WriteString("[\"guild\"] = {\n[\"Version\"] = 1,\n[\"Roster\"] = {\n")
	for i, e := range g.Roster {
		b.WriteString("{\n")
		kv("Uid", e.UID)
		kv("Kind", e.Kind)
		kv("Name", e.Name)
		kv("Actor", e.Actor)
		kv("Rank", e.Rank)
		kv("Guild", e.Guild)
		kv("At", e.At)
		fmt.Fprintf(b, "}, -- [%d]\n", i+1)
	}
	b.WriteString("},\n")
	if bank := g.Bank; bank != nil {
		b.WriteString("[\"Bank\"] = {\n")
		kv("At", bank.At)
		kv("Guild", bank.Guild)
		kv("Money", bank.Money)
		b.WriteString("[\"Tabs\"] = {\n")
		for i, tab := range bank.Tabs {
			b.WriteString("{\n")
			kv("Index", tab.Index)
			kv("Name", tab.Name)
			kv("Icon", tab.Icon)
			b.WriteString("[\"Items\"] = {\n")
			for j, it := range tab.Items {
				b.WriteString("{\n")
				kv("Slot", it.Slot)
				kv("Item", it.Item)
				kv("Count", it.Count)
				kv("Name", it.Name)
				fmt.Fprintf(b, "}, -- [%d]\n", j+1)
			}
			fmt.Fprintf(b, "},\n}, -- [%d]\n", i+1)
		}
		b.WriteString("},\n},\n")
	}
	b.WriteString("[\"BankLog\"] = {\n")
	for i, e := range g.BankLog {
		b.WriteString("{\n")
		kv("Uid", e.UID)
		kv("Tab", e.Tab)
		kv("Kind", e.Kind)
		kv("Name", e.Name)
		kv("Item", e.Item)
		kv("ItemName", e.ItemName)
		kv("Count", e.Count)
		kv("Money", e.Money)
		kv("ToTab", e.ToTab)
		kv("At", e.At)
		fmt.Fprintf(b, "}, -- [%d]\n", i+1)
	}
	b.WriteString("},\n")
	if cal := g.Calendar; cal != nil {
		b.WriteString("[\"Calendar\"] = {\n")
		kv("At", cal.At)
		kv("Guild", cal.Guild)
		kv("From", cal.From)
		kv("To", cal.To)
		b.WriteString("[\"Events\"] = {\n")
		for i, e := range cal.Events {
			b.WriteString("{\n")
			kv("Uid", e.UID)
			kv("Title", e.Title)
			kv("CalendarType", e.CalendarType)
			kv("Type", e.Type)
			kv("Starts", e.Starts)
			kv("Creator", e.Creator)
			kv("Description", e.Description)
			fmt.Fprintf(b, "}, -- [%d]\n", i+1)
		}
		b.WriteString("},\n},\n")
	}
	b.WriteString("},\n")
}

// guildSample is the guild data of docs/cr-guild-sync.md, plus a roster event
// of another guild.
func guildSample() *GuildData {
	return &GuildData{
		Roster: []RosterEvent{
			{UID: "r-2", Kind: "promote", Name: "Кексик", Actor: "Данпиэль", Rank: "Офицер", Guild: "Chain Reaction", At: 1796413600},
			{UID: "r-1", Kind: "kick", Name: "Тошка", Actor: "Данпиэль", Guild: "Chain Reaction", At: 1796413531},
			{UID: "r-x", Kind: "join", Name: "Чужой", Guild: "Other Guild", At: 1796413000},
		},
		Bank: &BankSnapshot{At: 1796413531, Guild: "Chain Reaction", Money: 12345678, Tabs: []BankTab{
			{Index: 1, Name: "Расходка", Icon: 133784, Items: []BankItem{{Slot: 1, Item: 13444, Count: 20, Name: "Major Mana Potion"}}},
			{Index: 2, Name: "Пусто", Icon: 134400, Items: []BankItem{}},
		}},
		BankLog: []BankLogEntry{
			{UID: "b-1", Tab: 1, Kind: "withdraw", Name: "Тошка", Item: 13444, ItemName: "Major Mana Potion", Count: 5, At: 1796410000},
			{UID: "b-2", Tab: 1, Kind: "move", Name: "Тошка", Item: 13444, ItemName: "Major Mana Potion", Count: 1, ToTab: 2, At: 1796410100},
		},
		Calendar: &CalendarSnapshot{At: 1796413531, Guild: "Chain Reaction", From: 1796342400, To: 1798934400, Events: []CalendarEvent{
			{UID: "cal-1", Title: "ОН рейд", CalendarType: "GUILD_EVENT", Type: "raid", Starts: 1796420700, Creator: "Данпиэль", Description: "Сбор у входа"},
			{UID: "cal-2", Title: "Собрание", CalendarType: "GUILD_ANNOUNCEMENT", Type: "meeting", Starts: 1796500000, Creator: "Данпиэль"},
		}},
	}
}

func writeFileLater(t *testing.T, path, content string) {
	t.Helper()
	var next time.Time
	if info, err := os.Stat(path); err == nil {
		next = info.ModTime().Add(2 * time.Second)
	} else {
		next = time.Now().Add(-time.Hour)
	}
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	require.NoError(t, os.Chtimes(path, next, next))
}

func award(uid string, at int64) Award {
	return Award{UID: uid, Raid: 42, Zone: 2717, Item: 18814, ItemName: "Choker of the Fire Lord", Name: "Тошка", Kind: "ms", Roll: 87, At: at, By: "Данпиэль", Changed: at}
}

var testNow = time.Date(2026, 12, 4, 12, 3, 0, 0, time.Local)

type harness struct {
	site     *fakeSite
	keys     *fakeKeychain
	notes    *notes
	st       *store.Store
	statPath string
	installs []string
	svc      *Service

	mu       sync.Mutex
	features Features
}

func (h *harness) setFeatures(f Features) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.features = f
}

func newHarness(t *testing.T, installs ...string) *harness {
	t.Helper()
	h := &harness{site: newFakeSite(t), keys: &fakeKeychain{}, notes: &notes{}, installs: installs, features: AllFeatures()}
	h.statPath = filepath.Join(t.TempDir(), "state.json")
	var err error
	h.st, err = store.Open(h.statPath)
	require.NoError(t, err)
	creds, _ := json.Marshal(Credentials{Server: h.site.srv.URL, Token: "crs_test", Name: "Данпиэль"})
	h.keys.value = string(creds)
	h.svc = h.newService()
	return h
}

func (h *harness) newService() *Service {
	return New(Config{
		Server: h.site.srv.URL, Keychain: h.keys.keychain(), Ledger: StoreLedger{Store: h.st},
		Installs: func() []string { return h.installs }, Notify: h.notes.notify,
		Features: func() Features { h.mu.Lock(); defer h.mu.Unlock(); return h.features },
		Now:      func() time.Time { return testNow },
	})
}

func TestSyncReservesAndAwards(t *testing.T) {
	t.Parallel()
	install := testInstall(t)
	noAddon := t.TempDir() // a Forever folder without the addon gets no file
	h := newHarness(t, install, noAddon)
	ctx := context.Background()
	first, second := award("uid-1", 1764870000), award("uid-2", 1764870100)
	writeSaved(t, savedPath(install, "ACCOUNT1"), first, second)
	h.site.set(func(f *fakeSite) {
		f.verdict = func(a Award) Result {
			if a.UID == "uid-2" {
				return Result{UID: a.UID, Status: "rejected", Error: "unknown character"}
			}
			return Result{UID: a.UID, Status: "added", Raid: 42}
		}
	})

	require.Equal(t, "Connected: Данпиэль", h.svc.Status().Label())
	h.svc.Sync(ctx)

	content, err := os.ReadFile(LootSyncPath(install))
	require.NoError(t, err)
	saved, err := os.Stat(savedPath(install, "ACCOUNT1"))
	require.NoError(t, err)
	// The site answered both awards: the file's time is the awards' upload
	// time. It has no guild data, so the other parts stay 0.
	want, sum := RenderLootSync(h.site.srv.URL, &h.site.sync, AllFeatures(), Uploaded{Awards: saved.ModTime().Unix()})
	require.Equal(t, string(want), string(content))
	require.Equal(t, sum, fileSHA(content))
	_, err = os.Stat(LootSyncPath(noAddon))
	require.ErrorIs(t, err, os.ErrNotExist)

	require.Equal(t, [][]string{{"uid-1", "uid-2"}}, h.site.postedUIDs())
	require.Equal(t, []Notice{
		{Kind: NoticeAwardsUploaded, Count: 1},
		{Kind: NoticeAwardsRejected, Count: 1, Detail: "unknown character"},
	}, h.notes.all())
	st := h.svc.Status()
	require.Equal(t, StateConnected, st.State)
	require.Equal(t, "Connected: Данпиэль · synced 12:03 · raids: 1", st.Label())
	require.Equal(t, "Chain Reaction", st.Guild)
	require.Equal(t, AllFeatures(), st.Features)
	require.Equal(t, FeatureStatus{At: testNow, Count: 1, Note: NoteAwardsUploaded}, st.Feature[FeatureLoot],
		"the awards went up after the raids were written")
	require.Equal(t, FeatureStatus{At: testNow, Count: 0, Note: NoteEventsWritten}, st.Feature[FeatureEvents])
	require.Equal(t, FeatureStatus{}, st.Feature[FeatureRoster], "no guild data saved")

	// Accepted and rejected versions are both remembered, in state.json.
	reopened, err := store.Open(h.statPath)
	require.NoError(t, err)
	require.Equal(t, h.site.srv.URL, reopened.Get().CRLootServer)
	require.Equal(t, map[string]string{"uid-1": first.Fingerprint(), "uid-2": second.Fingerprint()}, reopened.Get().CRLootSent)
	require.Equal(t, map[string]int64{"awards": saved.ModTime().Unix(), "roster": 0, "bank": 0, "calendar": 0, "raids": 0, "signups": 0, "orders": 0, "kills": 0},
		reopened.Get().CRLootUploaded)

	// Nothing changed: a conditional GET, no upload, the file untouched.
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, os.Chtimes(LootSyncPath(install), old, old))
	h.svc.Sync(ctx)
	require.Equal(t, 1, h.site.count(func(f *fakeSite) int { return f.conditional }))
	require.Len(t, h.site.postedUIDs(), 1)
	info, err := os.Stat(LootSyncPath(install))
	require.NoError(t, err)
	require.True(t, info.ModTime().Equal(old))

	// An addon update puts the stub back: the next pass restores the file.
	require.NoError(t, os.WriteFile(LootSyncPath(install), []byte("-- stub\n"), 0o644))
	h.svc.Sync(ctx)
	content, err = os.ReadFile(LootSyncPath(install))
	require.NoError(t, err)
	require.Equal(t, string(want), string(content))

	// A changed award and a new one go up; the unchanged one does not. The
	// upload notice is shown once per run.
	changed := first
	changed.Deleted, changed.Changed = true, first.Changed+60
	third := award("uid-3", 1764870200)
	writeSaved(t, savedPath(install, "ACCOUNT1"), changed, second, third)
	h.svc.Sync(ctx)
	require.Equal(t, [][]string{{"uid-1", "uid-2"}, {"uid-1", "uid-3"}}, h.site.postedUIDs())
	require.Len(t, h.notes.all(), 2)

	// A restart does not resend: the fingerprints come from state.json.
	restarted := h.newService()
	restarted.Sync(ctx)
	require.Len(t, h.site.postedUIDs(), 2)

	// Uids no file has any more are dropped from the ledger.
	writeSaved(t, savedPath(install, "ACCOUNT1"), third)
	restarted.Sync(ctx)
	require.Len(t, h.site.postedUIDs(), 2)
	require.Equal(t, map[string]string{"uid-3": third.Fingerprint()}, h.st.Get().CRLootSent)
}

func TestSyncAwardsFromEveryAccountAndInstall(t *testing.T) {
	t.Parallel()
	a, b := testInstall(t), testInstall(t)
	h := newHarness(t, a, b)
	require.NoError(t, os.MkdirAll(filepath.Dir(savedPath(a, "[ACCOUNT2]")), 0o755))
	stale, fresh := award("shared", 100), award("shared", 100)
	fresh.Roll, fresh.Changed = 99, 200 // the same award, changed later in another copy
	writeSaved(t, savedPath(a, "ACCOUNT1"), award("a1", 1), stale)
	writeSaved(t, savedPath(a, "[ACCOUNT2]"), award("a2", 2))
	writeSaved(t, savedPath(b, "ACCOUNT1"), award("b1", 3), fresh)

	h.svc.Sync(context.Background())
	require.Equal(t, [][]string{{"a1", "a2", "b1", "shared"}}, h.site.postedUIDs())
	h.site.mu.Lock()
	for _, x := range h.site.posts[0] {
		if x.UID == "shared" {
			require.Equal(t, int64(99), x.Roll)
		}
	}
	h.site.mu.Unlock()
	for _, dir := range []string{a, b} {
		content, err := os.ReadFile(LootSyncPath(dir))
		require.NoError(t, err)
		require.NotEmpty(t, fileSHA(content))
	}
}

func TestSyncAwardsInBatches(t *testing.T) {
	t.Parallel()
	install := testInstall(t)
	h := newHarness(t, install)
	var awards []Award
	for i := range 450 {
		awards = append(awards, award(fmt.Sprintf("uid-%03d", i), int64(1000+i)))
	}
	writeSaved(t, savedPath(install, "ACCOUNT1"), awards...)
	h.svc.Sync(context.Background())
	posted := h.site.postedUIDs()
	require.Len(t, posted, 3)
	require.Len(t, posted[0], 200)
	require.Len(t, posted[1], 200)
	require.Len(t, posted[2], 50)
	require.Equal(t, "uid-000", posted[0][0])
	require.Equal(t, []Notice{{Kind: NoticeAwardsUploaded, Count: 450}}, h.notes.all())
	require.Len(t, h.st.Get().CRLootSent, 450)
}

func TestSyncRetriesAfterServerError(t *testing.T) {
	t.Parallel()
	install := testInstall(t)
	h := newHarness(t, install)
	writeSaved(t, savedPath(install, "ACCOUNT1"), award("uid-1", 1))
	h.site.set(func(f *fakeSite) { f.awardStatus = http.StatusBadGateway })
	h.svc.Sync(context.Background())
	st := h.svc.Status()
	require.Equal(t, StateError, st.State)
	require.Equal(t, "http:502", st.Message)
	require.Equal(t, "Error: the site answered 502", st.Label())
	require.Equal(t, "http:502", st.Feature[FeatureLoot].Err)
	require.Empty(t, h.st.Get().CRLootSent)
	require.FileExists(t, LootSyncPath(install), "reserves are written even when the upload fails")

	// Unknown statuses are not final either.
	h.site.set(func(f *fakeSite) {
		f.awardStatus = 0
		f.verdict = func(a Award) Result { return Result{UID: a.UID, Status: "later"} }
	})
	h.svc.Sync(context.Background())
	require.Empty(t, h.st.Get().CRLootSent)

	h.site.set(func(f *fakeSite) {
		f.verdict = func(a Award) Result { return Result{Status: "exists"} } // uid left out: matched by order
	})
	h.svc.Sync(context.Background())
	require.Len(t, h.site.postedUIDs(), 3)
	require.Contains(t, h.st.Get().CRLootSent, "uid-1")
	require.Equal(t, StateConnected, h.svc.Status().State)
}

func TestSyncRetriesUnreadableSavedVariables(t *testing.T) {
	t.Parallel()
	install := testInstall(t)
	h := newHarness(t, install)
	path := savedPath(install, "ACCOUNT1")
	writeSaved(t, path, award("uid-1", 1))
	h.svc.Sync(context.Background())
	require.Len(t, h.site.postedUIDs(), 1)

	// WoW is mid-write: nothing is sent, nothing forgotten, no error shown.
	writeFileLater(t, path, "\nChronicleCompanionForeverDB = {\n[\"loot\"] = {\n[\"Awards\"] = {\n{\n[\"Uid\"] = \"uid-")
	h.svc.Sync(context.Background())
	require.Len(t, h.site.postedUIDs(), 1)
	require.Contains(t, h.st.Get().CRLootSent, "uid-1")
	require.Equal(t, StateConnected, h.svc.Status().State)

	// A failed file is read again on the next pass, even with the same time.
	info, err := os.Stat(path)
	require.NoError(t, err)
	writeSaved(t, path, award("uid-1", 1), award("uid-2", 2))
	require.NoError(t, os.Chtimes(path, info.ModTime(), info.ModTime()))
	h.svc.Sync(context.Background())
	require.Equal(t, [][]string{{"uid-1"}, {"uid-2"}}, h.site.postedUIDs())
}

func TestSyncUnauthorizedDisconnects(t *testing.T) {
	t.Parallel()
	install := testInstall(t)
	h := newHarness(t, install)
	writeSaved(t, savedPath(install, "ACCOUNT1"), award("uid-1", 1))
	h.site.set(func(f *fakeSite) { f.syncStatus = http.StatusUnauthorized })
	h.svc.Sync(context.Background())
	st := h.svc.Status()
	require.Equal(t, StateDisconnected, st.State)
	require.Equal(t, ReasonRevoked, st.Message)
	require.Equal(t, "Not connected: the sign-in was revoked on the site", st.Label())
	require.Equal(t, []Notice{{Kind: NoticeSigninRevoked, Detail: strings.TrimPrefix(h.site.srv.URL, "http://")}}, h.notes.all())
	require.Empty(t, h.keys.get())
	require.Empty(t, h.site.postedUIDs())

	h.svc.Sync(context.Background())
	h.site.mu.Lock()
	require.Equal(t, 1, h.site.syncCalls, "no requests while disconnected")
	h.site.mu.Unlock()
}

func TestSyncNotAnOfficer(t *testing.T) {
	t.Parallel()
	install := testInstall(t)
	h := newHarness(t, install)
	writeSaved(t, savedPath(install, "ACCOUNT1"), award("uid-1", 1))

	h.site.set(func(f *fakeSite) { f.officer = false })
	h.svc.Sync(context.Background())
	require.Equal(t, "Not an officer: Данпиэль", h.svc.Status().Label())
	h.site.mu.Lock()
	require.Equal(t, 0, h.site.syncCalls, "the loot endpoints are left alone")
	h.site.mu.Unlock()

	// Promoted: picked up on the next pass. Then demoted: the loot endpoints say 403.
	h.site.set(func(f *fakeSite) { f.officer = true })
	h.svc.Sync(context.Background())
	require.Equal(t, StateConnected, h.svc.Status().State)
	require.Len(t, h.site.postedUIDs(), 1)

	writeSaved(t, savedPath(install, "ACCOUNT1"), award("uid-1", 1), award("uid-2", 2))
	h.site.set(func(f *fakeSite) { f.awardStatus = http.StatusForbidden })
	h.svc.Sync(context.Background())
	require.Equal(t, StateNotOfficer, h.svc.Status().State)
	require.NotEmpty(t, h.keys.get(), "403 keeps the sign-in")
	require.NotContains(t, h.st.Get().CRLootSent, "uid-2")
}

func TestCredentialsOfAnotherSiteAreNotUsed(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testInstall(t))
	creds, _ := json.Marshal(Credentials{Server: "https://cr.danpiel.net", Token: "crs_test"})
	h.keys.value = string(creds)
	svc := h.newService()
	require.Equal(t, StateDisconnected, svc.Status().State)
	svc.Sync(context.Background())
	h.site.mu.Lock()
	require.Zero(t, h.site.meCalls+h.site.syncCalls)
	h.site.mu.Unlock()
	require.NotEmpty(t, h.keys.get(), "left for its own site")
}

func TestDisconnectRevokes(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testInstall(t))
	h.svc.Disconnect(context.Background())
	require.Equal(t, 1, h.site.count(func(f *fakeSite) int { return f.revokes }))
	require.Empty(t, h.keys.get())
	require.Equal(t, "Not connected", h.svc.Status().Label())
}

func TestRunSyncsOnTickAndOnDemand(t *testing.T) {
	t.Parallel()
	h := newHarness(t, testInstall(t))
	h.svc.cfg.Interval = time.Hour
	statuses := make(chan Status, 16)
	h.svc.cfg.OnStatus = func(s Status) { statuses <- s }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.svc.Run(ctx)
	waitSync := func() {
		for {
			select {
			case s := <-statuses:
				if !s.LastSync.IsZero() {
					return
				}
			case <-time.After(10 * time.Second):
				t.Fatal("no sync")
			}
		}
	}
	waitSync()
	h.svc.SyncNow()
	waitSync()
	h.site.mu.Lock()
	require.Equal(t, 2, h.site.syncCalls)
	h.site.mu.Unlock()
}

func TestNormalizeServer(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"":                        DefaultServer,
		"https://cr.danpiel.net":  "https://cr.danpiel.net",
		"https://cr.danpiel.net/": "https://cr.danpiel.net",
		" http://127.0.0.1:8080 ": "http://127.0.0.1:8080",
		"https://example.test/cr": "https://example.test/cr",
	} {
		got, err := NormalizeServer(in)
		require.NoError(t, err, in)
		require.Equal(t, want, got, in)
	}
	for _, bad := range []string{"cr.danpiel.net", "ftp://cr.danpiel.net", "https://", "https://u:p@cr.danpiel.net", "https://cr.danpiel.net/?x=1"} {
		_, err := NormalizeServer(bad)
		require.Error(t, err, bad)
	}
}

func TestStatusLabels(t *testing.T) {
	t.Parallel()
	require.Equal(t, "Not connected", Status{}.Label())
	require.Equal(t, "Connection denied", Status{Message: ReasonDenied}.Label())
	require.Equal(t, "Connecting: waiting for a code…", Status{State: StatePairing}.Label())
	require.Equal(t, "Code ABCD-EFGH: confirm it in the browser…", Status{State: StatePairing, Code: "ABCD-EFGH"}.Label())
	require.Equal(t, "Connected: Тошка · raids: 0", Status{State: StateConnected, Name: "Тошка", HaveRaids: true}.Label())
	require.Equal(t, "Not an officer", Status{State: StateNotOfficer}.Label())
	require.Equal(t, "Error: no connection to the site", Status{State: StateError, Message: ReasonOffline}.Label())
	require.Equal(t, "Error: the site refuses data of guild A:B", Status{State: StateError, Message: "wrong_guild:A:B"}.Label())
	require.True(t, Status{State: StateError}.Connected())
	require.False(t, Status{State: StatePairing}.Connected())
	require.Equal(t, "not_officer", StateNotOfficer.String())

	reason, detail := SplitReason("wrong_guild:A:B")
	require.Equal(t, ReasonWrongGuild, reason)
	require.Equal(t, "A:B", detail)
	reason, detail = SplitReason(ReasonOffline)
	require.Equal(t, ReasonOffline, reason)
	require.Empty(t, detail)

	require.Equal(t, Features{true, true, true, true, true, true}, AllFeatures())
	for _, name := range FeatureNames {
		require.True(t, AllFeatures().On(name), name)
		require.False(t, Features{}.On(name), name)
	}
	require.False(t, AllFeatures().On("nope"))
}
