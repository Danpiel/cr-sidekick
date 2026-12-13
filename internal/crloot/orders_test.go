package crloot

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// writeSavedOrders writes a SavedVariables file with the craft order records
// taken in game and no awards, the way WoW serializes it.
func writeSavedOrders(t *testing.T, path string, orders ...GameOrder) {
	t.Helper()
	var b strings.Builder
	b.WriteString("\nChronicleCompanionForeverDB = {\n[\"loot\"] = {\n[\"Version\"] = 1,\n[\"Awards\"] = {\n},\n[\"Orders\"] = {\n")
	for i, o := range orders {
		fmt.Fprintf(&b, "{\n[\"Uid\"] = %s,\n[\"Kind\"] = %s,\n[\"Name\"] = %s,\n", luaString(o.UID), luaString(o.Kind), luaString(o.Name))
		switch o.Kind {
		case OrderNew:
			fmt.Fprintf(&b, "[\"Recipe\"] = %d,\n[\"Crafter\"] = %s,\n[\"Note\"] = %s,\n", o.Recipe, luaString(o.Crafter), luaString(o.Note))
		case OrderMove:
			fmt.Fprintf(&b, "[\"Order\"] = %d,\n[\"Status\"] = %s,\n", o.Order, luaString(o.Status))
		}
		fmt.Fprintf(&b, "[\"At\"] = %d,\n[\"Changed\"] = %d,\n[\"By\"] = %s,\n}, -- [%d]\n", o.At, o.Changed, luaString(o.By), i+1)
	}
	b.WriteString("},\n},\n}\n")
	writeFileLater(t, path, b.String())
}

// asSentOrders is what the site decodes of records: Changed is not uploaded.
func asSentOrders(orders ...GameOrder) []GameOrder {
	out := make([]GameOrder, len(orders))
	for i, o := range orders {
		o.Changed = 0
		out[i] = o
	}
	return out
}

func ordersInLedger(h *harness) int {
	n := 0
	for key := range h.st.Get().CRLootSent {
		if strings.HasPrefix(key, orderKeyPrefix) {
			n++
		}
	}
	return n
}

// A craft order record taken in game goes up once per version, only with the
// fields of its kind. The site's answer is asked again after it created or
// changed an order, so LootSync.lua shows the order together with the upload
// time that tells the addon the site has it; when that second answer fails,
// the time waits for the next pass.
func TestOrders(t *testing.T) {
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
	// The fake site creates an order for a new record and applies an answer to
	// order 42, and its sync answer changes with each.
	h.site.set(func(f *fakeSite) {
		f.orderVerdict = func(o GameOrder) orderResult {
			switch {
			case o.Kind == OrderNew && o.Recipe == 99903:
				f.sync.Orders = append(f.sync.Orders, CraftOrder{ID: 43, Recipe: o.Recipe, Name: "Плащ из рунной ткани", Crafter: o.Crafter,
					ForName: o.Name, ForSlug: "тошка-фамилия", Note: o.Note, Status: "open", At: o.At, Updated: o.At})
				f.etag += "'"
				return orderResult{Result: Result{UID: o.UID, Status: "created"}, Order: 43}
			case o.Kind == OrderMove && o.Order == 42:
				f.etag += "'"
				return orderResult{Result: Result{UID: o.UID, Status: "updated"}, Order: 42}
			case o.Kind == OrderMove && o.Order == 7:
				return orderResult{Result: Result{UID: o.UID, Status: "unchanged"}, Order: 7}
			}
			return orderResult{Result: Result{UID: o.UID, Status: "rejected", Error: "unknown recipe"}}
		}
	})

	ask := GameOrder{UID: "o:Тошка:1764870000", Kind: OrderNew, Name: "Тошка", Recipe: 99903, Crafter: "danpiel-evergrowing",
		Note: "к пятнице", At: 1764870000, Changed: 1764870005, By: "Данпиэль"}
	accept := GameOrder{UID: "m:42:Danpiel", Kind: OrderMove, Name: "Danpiel", Order: 42, Status: "accepted", At: 1764870100,
		Changed: 1764870101, By: "Данпиэль"}
	plain := GameOrder{UID: "o:Вася:1764870200", Kind: OrderNew, Name: "Вася", Recipe: 99903, Crafter: "danpiel-evergrowing",
		At: 1764870200, Changed: 1764870201, By: "Данпиэль"}
	writeSavedOrders(t, path, accept, plain, ask)
	h.svc.Sync(ctx)
	require.Equal(t, [][]GameOrder{asSentOrders(ask, accept, plain)}, h.site.orderPosts, "in the order the players did them")
	require.Equal(t, map[string]any{"orders": []any{
		map[string]any{"uid": "o:Тошка:1764870000", "kind": "new", "name": "Тошка", "recipe": float64(99903),
			"crafter": "danpiel-evergrowing", "note": "к пятнице", "at": float64(1764870000), "by": "Данпиэль"},
		map[string]any{"uid": "m:42:Danpiel", "kind": "move", "name": "Danpiel", "order": float64(42), "status": "accepted",
			"at": float64(1764870100), "by": "Данпиэль"},
		map[string]any{"uid": "o:Вася:1764870200", "kind": "new", "name": "Вася", "recipe": float64(99903),
			"crafter": "danpiel-evergrowing", "at": float64(1764870200), "by": "Данпиэль"},
	}}, h.site.orderRaw[0], "the fields of the kind; an empty note is left out")
	require.Equal(t, 2, h.site.count(func(f *fakeSite) int { return f.syncCalls }), "the answer is asked again after the change")
	text := readSync()
	require.Contains(t, text, "\t\t{ id = 43, recipe = 99903,")
	require.Contains(t, text, fmt.Sprintf("signups = 0, orders = %d, kills = 0 },", modTime()))
	require.Equal(t, FeatureStatus{At: testNow, Count: 3, Note: NoteOrdersUploaded}, h.svc.Status().Feature[FeatureLoot])
	require.Equal(t, ask.Fingerprint(), h.st.Get().CRLootSent[orderKeyPrefix+ask.UID])
	require.Equal(t, 3, ordersInLedger(h))
	require.Equal(t, modTime(), h.st.Get().CRLootUploaded["orders"])

	// Nothing new: no upload, one conditional GET.
	h.svc.Sync(ctx)
	require.Len(t, h.site.orderPosts, 1)
	require.Equal(t, 3, h.site.count(func(f *fakeSite) int { return f.syncCalls }))

	// A later answer to the same order by the same character replaces the
	// record and goes up again, but the second answer fails: the upload time
	// stays until a pass reads the site after it.
	before := modTime()
	done := accept
	done.Status, done.At, done.Changed = "done", accept.At+500, accept.Changed+500
	writeSavedOrders(t, path, done, plain, ask)
	h.site.set(func(f *fakeSite) {
		verdict := f.orderVerdict
		f.orderVerdict = func(o GameOrder) orderResult {
			f.syncStatus = http.StatusBadGateway
			return verdict(o)
		}
	})
	h.svc.Sync(ctx)
	require.Equal(t, asSentOrders(done), h.site.orderPosts[1])
	require.Contains(t, readSync(), fmt.Sprintf("orders = %d, kills = 0 },", before), "not yet")
	require.Equal(t, before, h.st.Get().CRLootUploaded["orders"])
	h.site.set(func(f *fakeSite) { f.syncStatus = 0 })
	h.svc.Sync(ctx)
	require.Len(t, h.site.orderPosts, 2, "answered: not sent again")
	require.Contains(t, readSync(), fmt.Sprintf("orders = %d, kills = 0 },", modTime()))
	require.Greater(t, modTime(), before)

	// Rejected and unchanged are final for their version; neither asks the site
	// again and both count as answered for the upload time.
	bad := GameOrder{UID: "o:Петя:1764871000", Kind: OrderNew, Name: "Петя", Recipe: 1, Crafter: "x", At: 1764871000, Changed: 1764871001,
		By: "Данпиэль"}
	retry := GameOrder{UID: "m:7:Danpiel", Kind: OrderMove, Name: "Danpiel", Order: 7, Status: "accepted", At: 1764871100, Changed: 1764871101,
		By: "Данпиэль"}
	writeSavedOrders(t, path, done, plain, ask, bad, retry)
	h.svc.Sync(ctx)
	require.Equal(t, asSentOrders(bad, retry), h.site.orderPosts[2])
	require.Contains(t, readSync(), fmt.Sprintf("orders = %d, kills = 0 },", modTime()))
	h.svc.Sync(ctx)
	require.Len(t, h.site.orderPosts, 3)
	require.Equal(t, 5, ordersInLedger(h))

	// The addon dropped its answered records: the ledger forgets them.
	writeSavedOrders(t, path)
	h.svc.Sync(ctx)
	require.Zero(t, ordersInLedger(h))

	// With loot switched off nothing goes up and orders is 0 in the file; the
	// orders the site sent are still in it.
	h.setFeatures(Features{Roster: true})
	writeSavedOrders(t, path, GameOrder{UID: "m:42:Danpiel2", Kind: OrderMove, Name: "Danpiel", Order: 42, Status: "done", At: 5, Changed: 6})
	h.svc.Sync(ctx)
	require.Len(t, h.site.orderPosts, 3)
	text = readSync()
	require.Contains(t, text, "signups = 0, orders = 0, kills = 0 },")
	require.Contains(t, text, "\t\t{ id = 43, recipe = 99903,")
}

// A site from before craft orders answers 404: that is no error of the sync,
// the records wait in the file and nothing is recorded for them, and they go up
// once the site has the endpoint.
func TestOrdersSiteWithoutEndpoint(t *testing.T) {
	t.Parallel()
	install := testInstall(t)
	h := newHarness(t, install)
	ctx := context.Background()
	path := savedPath(install, "ACCOUNT1")
	ask := GameOrder{UID: "o:Тошка:1764870000", Kind: OrderNew, Name: "Тошка", Recipe: 99903, Crafter: "c", At: 1764870000, Changed: 1764870005,
		By: "Данпиэль"}
	writeSavedOrders(t, path, ask)
	h.site.set(func(f *fakeSite) { f.noOrders = true })

	h.svc.Sync(ctx)
	st := h.svc.Status()
	require.Equal(t, StateConnected, st.State)
	require.Empty(t, st.Feature[FeatureLoot].Err)
	require.Len(t, h.site.orderPosts, 1)
	require.Zero(t, ordersInLedger(h))
	require.Zero(t, h.st.Get().CRLootUploaded["orders"], "the site has not answered")
	b, err := os.ReadFile(LootSyncPath(install))
	require.NoError(t, err)
	require.Contains(t, string(b), "signups = 0, orders = 0, kills = 0 },")
	require.Contains(t, string(b), "\tcrafts = { professions = {}, crafters = {}, recipes = {} },\n\torders = {},\n")

	h.svc.Sync(ctx)
	require.Len(t, h.site.orderPosts, 2, "tried again on the next pass")
	require.Equal(t, StateConnected, h.svc.Status().State)

	h.site.set(func(f *fakeSite) { f.noOrders = false })
	h.svc.Sync(ctx)
	require.Len(t, h.site.orderPosts, 3)
	require.Equal(t, 1, ordersInLedger(h))
	require.NotZero(t, h.st.Get().CRLootUploaded["orders"])
}

// Records go up in batches of at most 50; a failed request leaves the rest for
// the next pass, and only final answers go into the ledger.
func TestOrdersInBatchesAndRetried(t *testing.T) {
	t.Parallel()
	install := testInstall(t)
	h := newHarness(t, install)
	ctx := context.Background()
	var orders []GameOrder
	for i := range 120 {
		name := fmt.Sprintf("Имя%03d", i)
		orders = append(orders, GameOrder{UID: fmt.Sprintf("o:%s:%d", name, 1000+i), Kind: OrderNew, Name: name, Recipe: 99903,
			Crafter: "c", At: int64(1000 + i), Changed: int64(1000 + i), By: "Данпиэль"})
	}
	writeSavedOrders(t, savedPath(install, "ACCOUNT1"), orders...)

	h.site.set(func(f *fakeSite) { f.orderStatus = http.StatusBadGateway })
	h.svc.Sync(ctx)
	st := h.svc.Status()
	require.Equal(t, StateError, st.State)
	require.Equal(t, "http:502", st.Feature[FeatureLoot].Err)
	require.Len(t, h.site.orderPosts, 1, "the first batch failed: the rest waits")
	require.Zero(t, ordersInLedger(h))

	// Statuses that are not final are sent again; results without a uid are
	// matched by order.
	h.site.set(func(f *fakeSite) {
		f.orderStatus = 0
		f.orderVerdict = func(o GameOrder) orderResult {
			if o.Name == "Имя000" {
				return orderResult{Result: Result{UID: o.UID, Status: "later"}}
			}
			return orderResult{Result: Result{Status: "unchanged"}}
		}
	})
	h.svc.Sync(ctx)
	require.Len(t, h.site.orderPosts, 4)
	require.Len(t, h.site.orderPosts[1], MaxOrdersPerRequest)
	require.Len(t, h.site.orderPosts[2], MaxOrdersPerRequest)
	require.Len(t, h.site.orderPosts[3], 20)
	require.Equal(t, 119, ordersInLedger(h))
	require.Equal(t, StateConnected, h.svc.Status().State)
	require.Equal(t, 2, h.site.count(func(f *fakeSite) int { return f.syncCalls }), "unchanged: the answer is not asked again")

	h.svc.Sync(ctx)
	require.Len(t, h.site.orderPosts, 5)
	require.Len(t, h.site.orderPosts[4], 1)
	require.Equal(t, "o:Имя000:1000", h.site.orderPosts[4][0].UID)
}

func TestOrdersFromSavedVariables(t *testing.T) {
	t.Parallel()
	orders, err := OrdersFromSavedVariables([]byte(`ChronicleCompanionForeverDB = { loot = { Orders = {
		{ ["Uid"] = "o:Тошка:1764870000", ["Kind"] = "new", ["Name"] = "Тошка", ["Recipe"] = 99903,
		  ["Crafter"] = "danpiel-evergrowing", ["Note"] = "к пятнице", ["At"] = 1764870000,
		  ["Changed"] = 1764870005, ["By"] = "Данпиэль", ["Order"] = 5, ["Status"] = "done" },
		{ ["Uid"] = "m:42:Danpiel", ["Kind"] = "move", ["Name"] = "Danpiel", ["Order"] = 42,
		  ["Status"] = "accepted", ["At"] = 1764870100, ["Changed"] = 1764870101, ["By"] = "Данпиэль", ["Recipe"] = 1 },
		{ Uid = "o:Вася:1", Kind = "new", Name = "Вася", Recipe = "7", Note = 5 },
		{ Kind = "new", Name = "A" },
		{ Uid = "o:B:2", Name = "B" },
		"junk",
	} } }`))
	require.NoError(t, err)
	require.Equal(t, []GameOrder{
		{UID: "o:Тошка:1764870000", Kind: "new", Name: "Тошка", Recipe: 99903, Crafter: "danpiel-evergrowing", Note: "к пятнице",
			At: 1764870000, Changed: 1764870005, By: "Данпиэль"},
		{UID: "m:42:Danpiel", Kind: "move", Name: "Danpiel", Order: 42, Status: "accepted", At: 1764870100, Changed: 1764870101, By: "Данпиэль"},
		{UID: "o:Вася:1", Kind: "new", Name: "Вася", Recipe: 7, Note: "5"},
	}, orders, "only the fields of the kind; records without Uid or Kind are skipped")

	orders, err = OrdersFromSavedVariables([]byte(`ChronicleCompanionForeverDB = { loot = {} }`))
	require.NoError(t, err)
	require.Empty(t, orders)

	// A file written like the game does, with comments between the records.
	path := savedPath(t.TempDir(), "A")
	require.NoError(t, os.MkdirAll(strings.TrimSuffix(path, SavedVariablesFile), 0o755))
	writeSavedOrders(t, path, GameOrder{UID: "o:A:1", Kind: OrderNew, Name: "A", Recipe: 3, Crafter: "c", Note: "n", At: 1, Changed: 2, By: "B"})
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	orders, err = OrdersFromSavedVariables(body)
	require.NoError(t, err)
	require.Len(t, orders, 1)
	require.Equal(t, "n", orders[0].Note)

	// Of the same uid in several files the most recently changed wins.
	older := &savedFile{orders: []GameOrder{{UID: "m:1:A", Kind: OrderMove, Name: "A", Order: 1, Status: "accepted", Changed: 10}}}
	newer := &savedFile{orders: []GameOrder{{UID: "m:1:A", Kind: OrderMove, Name: "A", Order: 1, Status: "done", Changed: 20}}}
	for _, files := range []map[string]*savedFile{{"a": older, "b": newer}, {"a": newer, "b": older}} {
		require.Equal(t, "done", mergeSaved(files).orders["m:1:A"].Status)
	}

	// Every field is part of the fingerprint.
	base := GameOrder{UID: "u", Kind: OrderNew, Name: "N", Recipe: 1, Crafter: "c", Note: "n", At: 1, Changed: 2, By: "B"}
	for name, changed := range map[string]GameOrder{
		"kind":    {UID: "u", Kind: OrderMove, Name: "N", Recipe: 1, Crafter: "c", Note: "n", At: 1, Changed: 2, By: "B"},
		"recipe":  {UID: "u", Kind: OrderNew, Name: "N", Recipe: 2, Crafter: "c", Note: "n", At: 1, Changed: 2, By: "B"},
		"crafter": {UID: "u", Kind: OrderNew, Name: "N", Recipe: 1, Crafter: "d", Note: "n", At: 1, Changed: 2, By: "B"},
		"note":    {UID: "u", Kind: OrderNew, Name: "N", Recipe: 1, Crafter: "c", Note: "m", At: 1, Changed: 2, By: "B"},
		"order":   {UID: "u", Kind: OrderNew, Name: "N", Recipe: 1, Crafter: "c", Note: "n", Order: 4, At: 1, Changed: 2, By: "B"},
		"status":  {UID: "u", Kind: OrderNew, Name: "N", Recipe: 1, Crafter: "c", Note: "n", Status: "done", At: 1, Changed: 2, By: "B"},
		"changed": {UID: "u", Kind: OrderNew, Name: "N", Recipe: 1, Crafter: "c", Note: "n", At: 1, Changed: 3, By: "B"},
		"by":      {UID: "u", Kind: OrderNew, Name: "N", Recipe: 1, Crafter: "c", Note: "n", At: 1, Changed: 2, By: "C"},
	} {
		require.NotEqual(t, base.Fingerprint(), changed.Fingerprint(), name)
	}
}
