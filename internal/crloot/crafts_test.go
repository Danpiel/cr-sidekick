package crloot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// lootSha is LootSyncSHA256 of a sync answer without craft orders.
func lootSha(raids []Raid, events []Event, f Features, up Uploaded) string {
	return LootSyncSHA256(raids, events, f, up, Crafts{}, nil)
}

func sampleCrafts() (Crafts, []CraftOrder) {
	crafts := Crafts{
		Professions: []CraftProfession{{ID: 197, Name: "Портняжное дело"}},
		Crafters: []Crafter{{Slug: "danpiel-evergrowing", Name: "Danpiel",
			Skills: []CraftSkill{{Profession: 197, Skill: 260, Max: 300}}}},
		Recipes: []Recipe{
			{ID: 99903, Profession: 197, Name: "Плащ из рунной ткани", NameEn: "Runecloth Cloak", Item: 13860,
				Search: "плащ из рунной ткани runecloth cloak", Crafters: []string{"danpiel-evergrowing"}},
			{ID: 99904, Profession: 197, Name: "Рецепт \"с кавычками\"", NameEn: "Odd\\Recipe\n", Search: "x"},
		},
	}
	orders := []CraftOrder{
		{ID: 42, Recipe: 99903, Name: "Плащ из рунной ткани", Profession: 197, Crafter: "danpiel-evergrowing", CrafterName: "Danpiel",
			ForSlug: "тошка-фамилия", ForName: "Тошка", Note: "к пятнице", Status: "open", At: 1764870000, Updated: 1764870000},
		{ID: 43, Recipe: 99904, Name: "q", Crafter: "danpiel-evergrowing", ForSlug: "в", ForName: "В", Note: "\"ждать\"\nзавтра\r\t",
			Status: "declined", At: 1764870100, Updated: 1764870200},
	}
	return crafts, orders
}

// A site from before craft orders sends neither key: the file still has both,
// as the empty forms, and the sha line is the one of an answer that sent them
// empty.
func TestRenderCraftsAndOrdersEmpty(t *testing.T) {
	t.Parallel()
	base := SyncResponse{Version: 1, Site: "https://cr.danpiel.net", Guild: "Chain Reaction", Generated: 5}
	got, sum := RenderLootSync("https://cr.danpiel.net", &base, AllFeatures(), Uploaded{})
	require.Contains(t, string(got), "\tevents = {},\n\tcrafts = { professions = {}, crafters = {}, recipes = {} },\n\torders = {},\n}\n")

	explicit := base
	explicit.Crafts = Crafts{Professions: []CraftProfession{}, Crafters: []Crafter{}, Recipes: []Recipe{}}
	explicit.Orders = []CraftOrder{}
	again, sum2 := RenderLootSync("https://cr.danpiel.net", &explicit, AllFeatures(), Uploaded{})
	require.Equal(t, string(got), string(again))
	require.Equal(t, sum, sum2, "absent and empty are the same answer")

	// The answer of an older site decodes to the empty forms.
	var old SyncResponse
	require.NoError(t, json.Unmarshal([]byte(`{"version":1,"raids":[]}`), &old))
	require.Nil(t, old.Orders)
	require.Nil(t, old.Crafts.Recipes)

	globals, err := DecodeSavedVariables(withoutAlias(t, got))
	require.NoError(t, err)
	root := globals[lootSyncGlobal].(*Table)
	crafts := root.Get("crafts").(*Table)
	for _, key := range []string{"professions", "crafters", "recipes"} {
		require.Equal(t, 0, crafts.Get(key).(*Table).Len(), key)
	}
	require.Equal(t, 0, root.Get("orders").(*Table).Len())
}

// Crafts and orders are written with plain identifier keys (no Lua keyword:
// the order's "for" is forSlug and forName), strings escaped, and read back by
// the decoder and by Lua.
func TestRenderCraftsAndOrders(t *testing.T) {
	t.Parallel()
	crafts, orders := sampleCrafts()
	sync := &SyncResponse{Version: 1, Site: "https://cr.danpiel.net", Guild: "Chain Reaction", Generated: 5, Crafts: crafts, Orders: orders}
	got, sum := RenderLootSync("https://cr.danpiel.net", sync, AllFeatures(), Uploaded{Orders: 1764870100})
	text := string(got)
	require.Contains(t, text, "\tuploaded = { awards = 0, roster = 0, bank = 0, calendar = 0, raids = 0, signups = 0, orders = 1764870100, kills = 0 },\n")
	require.Contains(t, text, "\t\tprofessions = { { id = 197, name = \"Портняжное дело\" } },\n")
	require.Contains(t, text, "\t\tcrafters = { { slug = \"danpiel-evergrowing\", name = \"Danpiel\", "+
		"skills = { { profession = 197, skill = 260, max = 300 } } } },\n")
	require.Contains(t, text, "\t\t\t{ id = 99903, profession = 197, name = \"Плащ из рунной ткани\", nameEn = \"Runecloth Cloak\", item = 13860,\n"+
		"\t\t\t\tsearch = \"плащ из рунной ткани runecloth cloak\", crafters = { \"danpiel-evergrowing\" } },\n")
	require.Contains(t, text, `name = "Рецепт \"с кавычками\"", nameEn = "Odd\\Recipe\n", item = 0,`)
	require.Contains(t, text, "search = \"x\", crafters = {} },\n", "a recipe nobody knows has an empty list")
	require.Contains(t, text, "\t\t{ id = 42, recipe = 99903, name = \"Плащ из рунной ткани\", profession = 197, crafter = \"danpiel-evergrowing\",\n"+
		"\t\t\tcrafterName = \"Danpiel\", forSlug = \"тошка-фамилия\", forName = \"Тошка\", note = \"к пятнице\", status = \"open\",\n"+
		"\t\t\tat = 1764870000, updated = 1764870000 },\n")
	require.Contains(t, text, `note = "\"ждать\"\nзавтра\r\009", status = "declined",`)
	require.Equal(t, sum, fileSHA(got))
	require.NotContains(t, text, "\r")

	globals, err := DecodeSavedVariables(withoutAlias(t, got))
	require.NoError(t, err)
	root := globals[lootSyncGlobal].(*Table)
	// Every key of crafts and orders is an identifier that is no Lua keyword.
	var walk func(v any)
	walk = func(v any) {
		tbl, ok := v.(*Table)
		if !ok {
			return
		}
		for _, k := range tbl.Keys() {
			if name, ok := k.(string); ok {
				require.False(t, luaKeywords[name], "Lua keyword as a key: "+name)
				require.Regexp(t, `^[A-Za-z_][A-Za-z0-9_]*$`, name)
			}
			walk(tbl.Get(k))
		}
	}
	walk(root.Get("crafts"))
	walk(root.Get("orders"))
	recipe := root.Get("crafts").(*Table).Get("recipes").(*Table).Get(2).(*Table)
	require.Equal(t, "Рецепт \"с кавычками\"", recipe.Get("name"))
	require.Equal(t, "Odd\\Recipe\n", recipe.Get("nameEn"))
	order := root.Get("orders").(*Table).Get(2).(*Table)
	require.Equal(t, "\"ждать\"\nзавтра\r\t", order.Get("note"))
	require.Equal(t, "declined", order.Get("status"))
	require.Equal(t, 1764870200.0, order.Get("updated"))
	require.Equal(t, 1764870100.0, root.Get("uploaded").(*Table).Get("orders"))

	path := filepath.Join(t.TempDir(), LootSyncFile)
	require.NoError(t, os.WriteFile(path, got, 0o644))
	runLua(t, "dofile("+luaString(path)+")\n"+`local s = ChronicleLootSync
assert(s.uploaded.orders == 1764870100)
assert(#s.crafts.professions == 1 and s.crafts.professions[1].id == 197)
assert(s.crafts.crafters[1].skills[1].skill == 260 and s.crafts.crafters[1].skills[1].max == 300)
assert(#s.crafts.recipes == 2 and s.crafts.recipes[1].crafters[1] == "danpiel-evergrowing" and #s.crafts.recipes[2].crafters == 0)
assert(s.crafts.recipes[1].search == "плащ из рунной ткани runecloth cloak" and s.crafts.recipes[1].item == 13860)
assert(#s.orders == 2 and s.orders[1].forSlug == "тошка-фамилия" and s.orders[1].forName == "Тошка")
assert(s.orders[1].crafterName == "Danpiel" and s.orders[1].status == "open" and s.orders[1].updated == 1764870000)
assert(s.orders[2].note == "\"ждать\"\nзавтра\r\t")
print("ok")
`)

	// With the loot switch off the catalog and the orders are still the site's;
	// only the upload time is 0.
	off, _ := RenderLootSync("https://cr.danpiel.net", sync, Features{Roster: true}, Uploaded{Orders: 5})
	require.Contains(t, string(off), "raids = 0, signups = 0, orders = 0, kills = 0 },")
	require.Contains(t, string(off), "\torders = {\n\t\t{ id = 42,")
}

// The sha256 line covers the crafts and the orders, so a change in either
// rewrites the file.
func TestLootSyncSHA256CoversCraftsAndOrders(t *testing.T) {
	t.Parallel()
	all := AllFeatures()
	crafts, orders := sampleCrafts()
	base := LootSyncSHA256(nil, nil, all, Uploaded{}, crafts, orders)
	require.NotEqual(t, lootSha(nil, nil, all, Uploaded{}), base)
	require.Equal(t, lootSha(nil, nil, all, Uploaded{}), LootSyncSHA256(nil, nil, all, Uploaded{}, Crafts{Recipes: []Recipe{}}, []CraftOrder{}),
		"absent and empty are the same")

	changed := append([]CraftOrder(nil), orders...)
	changed[0].Status = "accepted"
	require.NotEqual(t, base, LootSyncSHA256(nil, nil, all, Uploaded{}, crafts, changed), "an order's status is covered")
	changed = append([]CraftOrder(nil), orders...)
	changed[1].Note = "x"
	require.NotEqual(t, base, LootSyncSHA256(nil, nil, all, Uploaded{}, crafts, changed), "an order's note is covered")
	require.NotEqual(t, base, LootSyncSHA256(nil, nil, all, Uploaded{}, crafts, orders[:1]), "the orders are covered")
	moved := crafts
	moved.Recipes = append([]Recipe(nil), crafts.Recipes...)
	moved.Recipes[0].Crafters = []string{"a", "b"}
	require.NotEqual(t, base, LootSyncSHA256(nil, nil, all, Uploaded{}, moved, orders), "a recipe's crafters are covered")
	moved = crafts
	moved.Crafters = []Crafter{{Slug: "danpiel-evergrowing", Name: "Danpiel", Skills: []CraftSkill{{Profession: 197, Skill: 261, Max: 300}}}}
	require.NotEqual(t, base, LootSyncSHA256(nil, nil, all, Uploaded{}, moved, orders), "a crafter's skill is covered")
	require.NotEqual(t, base, LootSyncSHA256(nil, nil, all, Uploaded{Orders: 1}, crafts, orders), "uploaded.orders is covered")

	// And the rendered file changes with it.
	a, _ := RenderLootSync("https://x", &SyncResponse{Version: 1, Crafts: crafts, Orders: orders}, all, Uploaded{})
	b, _ := RenderLootSync("https://x", &SyncResponse{Version: 1, Crafts: crafts, Orders: orders[:1]}, all, Uploaded{})
	require.NotEqual(t, fileSHA(a), fileSHA(b))
	require.True(t, strings.Contains(string(a), "id = 43") && !strings.Contains(string(b), "id = 43"))
}
