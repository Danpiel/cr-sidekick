package crloot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// writeSavedSignups writes a SavedVariables file with the signups taken in
// game and no awards, the way WoW serializes it: a nil Reserves is left out,
// an empty one is an empty table.
func writeSavedSignups(t *testing.T, path string, signups ...GameSignup) {
	t.Helper()
	var b strings.Builder
	b.WriteString("\nChronicleCompanionForeverDB = {\n[\"loot\"] = {\n[\"Version\"] = 1,\n[\"Awards\"] = {\n},\n[\"Signups\"] = {\n")
	for i, x := range signups {
		fmt.Fprintf(&b, "{\n[\"Uid\"] = %s,\n[\"Raid\"] = %d,\n[\"Name\"] = %s,\n[\"Status\"] = %s,\n",
			luaString(x.UID), x.Raid, luaString(x.Name), luaString(x.Status))
		if x.Spec != "" {
			fmt.Fprintf(&b, "[\"Spec\"] = %s,\n", luaString(x.Spec))
		}
		if x.Reserves != nil {
			b.WriteString("[\"Reserves\"] = {\n")
			for j, id := range x.Reserves {
				fmt.Fprintf(&b, "%d, -- [%d]\n", id, j+1)
			}
			b.WriteString("},\n")
		}
		fmt.Fprintf(&b, "[\"At\"] = %d,\n[\"Changed\"] = %d,\n[\"By\"] = %s,\n}, -- [%d]\n", x.At, x.Changed, luaString(x.By), i+1)
	}
	b.WriteString("},\n},\n}\n")
	writeFileLater(t, path, b.String())
}

// asSent is what the site decodes of signups: Changed is not uploaded.
func asSent(signups ...GameSignup) []GameSignup {
	out := make([]GameSignup, len(signups))
	for i, x := range signups {
		x.Changed = 0
		out[i] = x
	}
	return out
}

// A signup taken in game goes up once per version, with its spec and reserves
// only when the record has them. The site's answer is asked again after it
// took one, so LootSync.lua shows the raid's signups together with the upload
// time that tells the addon the site has them; when that second answer fails,
// the time waits for the next pass.
func TestSignups(t *testing.T) {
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
	// The fake site applies a signup to its raid 42 the way the raid's page
	// does and changes its ETag. A late signup finds the reserves closed.
	h.site.set(func(f *fakeSite) {
		f.signupVerdict = func(x GameSignup) signupResult {
			if x.Raid != 42 {
				return signupResult{Result: Result{UID: x.UID, Status: "rejected", Error: "на сайте нет рейда"}}
			}
			slug := strings.ToLower(x.Name) + "-фамилия"
			if x.Name == "Кексик" {
				return signupResult{Result: Result{UID: x.UID, Status: "unchanged", Raid: 42, Error: "софт-резервы закрыты"}, Slug: slug,
					Reserves: []int64{}}
			}
			r := &f.sync.Raids[0]
			var signups []Signup
			for _, s := range r.Signups {
				if s.Name != x.Name {
					signups = append(signups, s)
				}
			}
			var declined []Declined
			for _, d := range r.Declined {
				if d.Name != x.Name {
					declined = append(declined, d)
				}
			}
			if x.Status == "no" {
				declined = append(declined, Declined{Name: x.Name, Slug: slug})
			} else {
				signups = append(signups, Signup{Name: x.Name, Slug: slug, Status: x.Status, Role: "healer", Spec: x.Spec})
			}
			r.Signups, r.Declined = signups, declined
			if x.Reserves != nil || x.Status == "no" {
				var reserves []Reserve
				for _, res := range r.Reserves {
					if res.Name != x.Name {
						reserves = append(reserves, res)
					}
				}
				if x.Status != "no" {
					for _, id := range x.Reserves {
						reserves = append(reserves, Reserve{Item: id, Name: x.Name, Slug: slug})
					}
				}
				r.Reserves = reserves
			}
			f.etag += "'"
			return signupResult{Result: Result{UID: x.UID, Status: "updated", Raid: 42}, Slug: slug, Reserves: x.Reserves}
		}
	})

	// Тошка comes as a healer and changes her reserve, Вася cannot come and
	// takes his reserves back, Данпиэль may come and leaves both alone.
	tosha := GameSignup{UID: "42:Тошка", Raid: 42, Name: "Тошка", Status: "yes", Spec: "priest_healer", Reserves: []int64{17076},
		At: 1764870100, Changed: 1764870110, By: "Данпиэль"}
	vasya := GameSignup{UID: "42:Вася", Raid: 42, Name: "Вася", Status: "no", Reserves: []int64{}, At: 1764870050, Changed: 1764870120,
		By: "Данпиэль"}
	dan := GameSignup{UID: "42:Данпиэль", Raid: 42, Name: "Данпиэль", Status: "maybe", At: 1764870200, Changed: 1764870200, By: "Данпиэль"}
	writeSavedSignups(t, path, tosha, vasya, dan)
	h.svc.Sync(ctx)
	require.Equal(t, [][]GameSignup{asSent(vasya, tosha, dan)}, h.site.signupPosts, "in the order the members made them")
	require.Equal(t, map[string]any{"signups": []any{
		map[string]any{"uid": "42:Вася", "raid": float64(42), "name": "Вася", "status": "no", "reserves": []any{},
			"at": float64(1764870050), "by": "Данпиэль"},
		map[string]any{"uid": "42:Тошка", "raid": float64(42), "name": "Тошка", "status": "yes", "spec": "priest_healer",
			"reserves": []any{float64(17076)}, "at": float64(1764870100), "by": "Данпиэль"},
		map[string]any{"uid": "42:Данпиэль", "raid": float64(42), "name": "Данпиэль", "status": "maybe",
			"at": float64(1764870200), "by": "Данпиэль"},
	}}, h.site.signupRaw[0], "spec and reserves only when the record has them; an empty Reserves goes as []")
	require.Equal(t, 2, h.site.count(func(f *fakeSite) int { return f.syncCalls }), "the answer is asked again after the change")
	text := readSync()
	require.Contains(t, text, "\t\t\treserves = { { item = 17076, name = \"Тошка\", slug = \"тошка-фамилия\" } },\n")
	require.Contains(t, text, "{ name = \"Тошка\", slug = \"тошка-фамилия\", status = \"yes\", role = \"healer\", group = 0, spec = \"priest_healer\", srChanged = 0 }")
	require.Contains(t, text, "\t\t\tdeclined = { { name = \"Вася\", slug = \"вася-фамилия\" } },\n")
	require.Contains(t, text, fmt.Sprintf("calendar = 0, raids = 0, signups = %d, orders = 0, kills = 0 },", modTime()))
	require.Equal(t, FeatureStatus{At: testNow, Count: 3, Note: NoteSignupsUploaded}, h.svc.Status().Feature[FeatureLoot])
	require.Equal(t, tosha.Fingerprint(), h.st.Get().CRLootSent[signupKeyPrefix+"42:Тошка"])
	require.NotEqual(t, vasya.Fingerprint(), func() string { v := vasya; v.Reserves = nil; return v.Fingerprint() }(),
		"an empty Reserves is another version than an absent one")

	// Nothing new: no upload, one conditional GET. The awards' ledger keeps
	// the signups' keys.
	h.svc.Sync(ctx)
	require.Len(t, h.site.signupPosts, 1)
	require.Equal(t, 3, h.site.count(func(f *fakeSite) int { return f.syncCalls }))

	// A newer signup of the same character goes up again, but the second
	// answer fails: the upload time stays until a pass reads the site after it.
	before := modTime()
	changed := tosha
	changed.Reserves, changed.Changed = []int64{18814, 17076}, tosha.Changed+60
	writeSavedSignups(t, path, changed, vasya, dan)
	h.site.set(func(f *fakeSite) {
		verdict := f.signupVerdict
		f.signupVerdict = func(x GameSignup) signupResult {
			f.syncStatus = http.StatusBadGateway
			return verdict(x)
		}
	})
	h.svc.Sync(ctx)
	require.Equal(t, asSent(changed), h.site.signupPosts[1])
	require.Contains(t, readSync(), fmt.Sprintf("signups = %d, orders = 0, kills = 0 },", before), "not yet: the file shows the raid as it was")
	require.NotContains(t, readSync(), "{ item = 18814, name = \"Тошка\"")
	require.Equal(t, before, h.st.Get().CRLootUploaded["signups"])

	h.site.set(func(f *fakeSite) { f.syncStatus = 0 })
	h.svc.Sync(ctx)
	require.Len(t, h.site.signupPosts, 2, "answered: not sent again")
	text = readSync()
	require.Contains(t, text, "{ item = 18814, name = \"Тошка\", slug = \"тошка-фамилия\" }, { item = 17076, name = \"Тошка\"")
	require.Contains(t, text, fmt.Sprintf("signups = %d, orders = 0, kills = 0 },", modTime()))
	require.Greater(t, modTime(), before)

	// A rejected signup is final for its version and notified; a signup the
	// site took without its reserves is final too. Both count as answered for
	// the upload time, and neither asks the site again.
	gone := GameSignup{UID: "7:Тошка", Raid: 7, Name: "Тошка", Status: "yes", At: changed.At + 60, Changed: changed.Changed + 60, By: "Данпиэль"}
	late := GameSignup{UID: "42:Кексик", Raid: 42, Name: "Кексик", Status: "yes", Reserves: []int64{19019}, At: gone.At + 60,
		Changed: gone.Changed + 60, By: "Данпиэль"}
	calls := h.site.count(func(f *fakeSite) int { return f.syncCalls })
	writeSavedSignups(t, path, changed, vasya, dan, gone, late)
	h.svc.Sync(ctx)
	require.Equal(t, asSent(gone, late), h.site.signupPosts[2])
	require.Contains(t, h.notes.all(), Notice{Kind: NoticeSignupsRejected, Count: 1, Detail: "на сайте нет рейда"})
	require.Equal(t, calls+1, h.site.count(func(f *fakeSite) int { return f.syncCalls }), "nothing changed on the site")
	require.Contains(t, readSync(), fmt.Sprintf("signups = %d, orders = 0, kills = 0 },", modTime()))
	h.svc.Sync(ctx)
	require.Len(t, h.site.signupPosts, 3)

	// The addon dropped its answered signups: the ledger forgets them.
	writeSavedSignups(t, path)
	h.svc.Sync(ctx)
	for key := range h.st.Get().CRLootSent {
		require.False(t, strings.HasPrefix(key, signupKeyPrefix), key)
	}

	// With loot switched off nothing goes up and signups is 0 in the file.
	h.setFeatures(Features{Roster: true})
	writeSavedSignups(t, path, GameSignup{UID: "42:Вася", Raid: 42, Name: "Вася", Status: "yes", At: late.At + 60, Changed: late.Changed + 60})
	h.svc.Sync(ctx)
	require.Len(t, h.site.signupPosts, 3)
	require.Contains(t, readSync(), "calendar = 0, raids = 0, signups = 0, orders = 0, kills = 0 },")
}

// Signups go up in batches; a failed request leaves the rest for the next
// pass, and only final answers go into the ledger.
func TestSignupsInBatchesAndRetried(t *testing.T) {
	t.Parallel()
	install := testInstall(t)
	h := newHarness(t, install)
	ctx := context.Background()
	var signups []GameSignup
	for i := range 120 {
		name := fmt.Sprintf("Имя%03d", i)
		signups = append(signups, GameSignup{UID: "42:" + name, Raid: 42, Name: name, Status: "yes", At: int64(1000 + i),
			Changed: int64(1000 + i), By: "Данпиэль"})
	}
	writeSavedSignups(t, savedPath(install, "ACCOUNT1"), signups...)
	inLedger := func() int {
		n := 0
		for key := range h.st.Get().CRLootSent {
			if strings.HasPrefix(key, signupKeyPrefix) {
				n++
			}
		}
		return n
	}

	h.site.set(func(f *fakeSite) { f.signupStatus = http.StatusBadGateway })
	h.svc.Sync(ctx)
	st := h.svc.Status()
	require.Equal(t, StateError, st.State)
	require.Equal(t, "http:502", st.Feature[FeatureLoot].Err)
	require.Len(t, h.site.signupPosts, 1, "the first batch failed: the rest waits")
	require.Zero(t, inLedger())

	// Statuses that are not final are sent again too; results without a uid
	// are matched by order.
	h.site.set(func(f *fakeSite) {
		f.signupStatus = 0
		f.signupVerdict = func(x GameSignup) signupResult {
			if x.Name == "Имя000" {
				return signupResult{Result: Result{UID: x.UID, Status: "later"}}
			}
			return signupResult{Result: Result{Status: "unchanged"}}
		}
	})
	h.svc.Sync(ctx)
	require.Len(t, h.site.signupPosts, 4)
	require.Len(t, h.site.signupPosts[1], MaxSignupsPerRequest)
	require.Len(t, h.site.signupPosts[2], MaxSignupsPerRequest)
	require.Len(t, h.site.signupPosts[3], 20)
	require.Equal(t, "42:Имя000", h.site.signupPosts[1][0].UID)
	require.Equal(t, 119, inLedger())
	require.Equal(t, StateConnected, h.svc.Status().State)
	require.Equal(t, 2, h.site.count(func(f *fakeSite) int { return f.syncCalls }), "unchanged: the answer is not asked again")

	h.svc.Sync(ctx)
	require.Len(t, h.site.signupPosts, 5)
	require.Equal(t, []string{"42:Имя000"}, []string{h.site.signupPosts[4][0].UID})
	require.Len(t, h.site.signupPosts[4], 1)
}

func TestSignupsFromSavedVariablesEdges(t *testing.T) {
	t.Parallel()
	signups, err := SignupsFromSavedVariables([]byte(`ChronicleCompanionForeverDB = { loot = { Signups = {
		{ Uid = "1:A", Raid = 1, Name = "A", Status = "yes", Reserves = "junk" },
		{ Uid = "2:B", Raid = 2, Name = "B", Status = "yes", Reserves = { 5, "6", 0, -1, "x" }, Spec = "" },
		{ Uid = "3:", Raid = 3, Status = "yes" },
		{ Raid = 4, Name = "C" },
		{ Uid = "5:D", Name = "D" },
		"junk",
	} } }`))
	require.NoError(t, err)
	require.Equal(t, []GameSignup{
		{UID: "1:A", Raid: 1, Name: "A", Status: "yes"},
		{UID: "2:B", Raid: 2, Name: "B", Status: "yes", Reserves: []int64{5, 6}},
	}, signups, "a Reserves that is no table is left alone; ids that are no item are dropped; records without Uid, Raid or Name are skipped")

	signups, err = SignupsFromSavedVariables([]byte(`ChronicleCompanionForeverDB = { loot = {} }`))
	require.NoError(t, err)
	require.Empty(t, signups)

	// Of the same uid in several files the most recently changed wins.
	older := &savedFile{signups: []GameSignup{{UID: "1:A", Raid: 1, Name: "A", Status: "yes", Changed: 10}}}
	newer := &savedFile{signups: []GameSignup{{UID: "1:A", Raid: 1, Name: "A", Status: "no", Changed: 20}}}
	for _, files := range []map[string]*savedFile{{"a": older, "b": newer}, {"a": newer, "b": older}} {
		require.Equal(t, "no", mergeSaved(files).signups["1:A"].Status)
	}
}

// A random's signup an officer entered in game goes up marked as a guest's,
// with the class the officer's game showed; a member's carries neither and
// keeps the fingerprint it had before guests, so nothing goes up again.
func TestGuestSignups(t *testing.T) {
	t.Parallel()
	signups, err := SignupsFromSavedVariables([]byte(`ChronicleCompanionForeverDB = { loot = { Signups = {
		{ Uid = "7:Тошка", Raid = 7, Name = "Тошка", Status = "yes", Reserves = { 18814 }, At = 5, Changed = 6, By = "Данпиэль",
			Guest = true, Class = "WARRIOR" },
		{ Uid = "7:Вася", Raid = 7, Name = "Вася", Status = "yes", Guest = "yes" },
	} } }`))
	require.NoError(t, err)
	require.Equal(t, []GameSignup{
		{UID: "7:Тошка", Raid: 7, Name: "Тошка", Status: "yes", Reserves: []int64{18814}, At: 5, Changed: 6, By: "Данпиэль",
			Guest: true, Class: "WARRIOR"},
		{UID: "7:Вася", Raid: 7, Name: "Вася", Status: "yes"},
	}, signups, "Guest is true only as a Lua true")

	body, err := json.Marshal(asSent(signups...))
	require.NoError(t, err)
	require.Equal(t, `[{"uid":"7:Тошка","raid":7,"name":"Тошка","status":"yes","reserves":[18814],"at":5,"by":"Данпиэль","guest":true,"class":"WARRIOR"},`+
		`{"uid":"7:Вася","raid":7,"name":"Вася","status":"yes","at":0,"by":""}]`, string(body))

	member := signups[1]
	require.Equal(t, fingerprint(member.UID, member.Raid, member.Name, member.Status, member.Spec, member.Reserves, member.At,
		member.Changed, member.By), member.Fingerprint())
	guest := signups[0]
	notGuest := guest
	notGuest.Guest, notGuest.Class = false, ""
	require.NotEqual(t, guest.Fingerprint(), notGuest.Fingerprint())
}
