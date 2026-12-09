package crloot

import (
	"fmt"
	"strings"
)

// Crafts is the site's crafts catalog in GET /api/loot/sync (docs/cr-loot-sync.md):
// the recipes the guild's characters know, who knows them, and the professions
// they belong to, for the addon's in-game craft orders.
type Crafts struct {
	Professions []CraftProfession `json:"professions"`
	Crafters    []Crafter         `json:"crafters"`
	Recipes     []Recipe          `json:"recipes"`
}

// CraftProfession names a profession by its id.
type CraftProfession struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Crafter is a guild character who knows some recipe, with its game first name
// and its professions' skill.
type Crafter struct {
	Slug   string       `json:"slug"`
	Name   string       `json:"name"`
	Skills []CraftSkill `json:"skills"`
}

// CraftSkill is a character's skill in one profession.
type CraftSkill struct {
	Profession int64 `json:"profession"`
	Skill      int64 `json:"skill"`
	Max        int64 `json:"max"`
}

// Recipe is a recipe a guild character knows.
type Recipe struct {
	ID         int64  `json:"id"`
	Profession int64  `json:"profession"`
	Name       string `json:"name"`
	NameEn     string `json:"nameEn"`
	// Item is the item it makes, 0 when not known.
	Item int64 `json:"item"`
	// Search is the lowercased names, which Lua cannot do for Cyrillic.
	Search string `json:"search"`
	// Crafters are the slugs of the characters who know it, best skill first.
	Crafters []string `json:"crafters"`
}

// CraftOrder is a craft order of the guild: active, or changed in the last 7
// days.
type CraftOrder struct {
	ID          int64  `json:"id"`
	Recipe      int64  `json:"recipe"`
	Name        string `json:"name"`
	Profession  int64  `json:"profession"`
	Crafter     string `json:"crafter"`
	CrafterName string `json:"crafterName"`
	ForSlug     string `json:"forSlug"`
	ForName     string `json:"forName"`
	Note        string `json:"note"`
	// Status is open, accepted, done, declined or cancelled.
	Status  string `json:"status"`
	At      int64  `json:"at"`
	Updated int64  `json:"updated"`
}

// normalizedCrafts returns c with absent lists as empty ones, so an older
// site's answer and an empty catalog hash and render the same.
func normalizedCrafts(c Crafts) Crafts {
	out := Crafts{Professions: c.Professions, Crafters: make([]Crafter, len(c.Crafters)), Recipes: make([]Recipe, len(c.Recipes))}
	if out.Professions == nil {
		out.Professions = []CraftProfession{}
	}
	for i, x := range c.Crafters {
		if x.Skills == nil {
			x.Skills = []CraftSkill{}
		}
		out.Crafters[i] = x
	}
	for i, r := range c.Recipes {
		if r.Crafters == nil {
			r.Crafters = []string{}
		}
		out.Recipes[i] = r
	}
	return out
}

func normalizedOrders(orders []CraftOrder) []CraftOrder {
	if orders == nil {
		return []CraftOrder{}
	}
	return orders
}

func luaStrings(list []string) string {
	entries := make([]string, len(list))
	for i, s := range list {
		entries[i] = luaString(s)
	}
	return luaList(entries)
}

// writeCrafts writes the crafts table of LootSync.lua; c is normalized. The
// keys are plain identifiers, none a Lua keyword (the order's "for" is
// forSlug and forName).
func writeCrafts(b *strings.Builder, c Crafts) {
	if len(c.Professions) == 0 && len(c.Crafters) == 0 && len(c.Recipes) == 0 {
		b.WriteString("\tcrafts = { professions = {}, crafters = {}, recipes = {} },\n")
		return
	}
	b.WriteString("\tcrafts = {\n")
	professions := make([]string, len(c.Professions))
	for i, p := range c.Professions {
		professions[i] = fmt.Sprintf("{ id = %d, name = %s }", p.ID, luaString(p.Name))
	}
	b.WriteString("\t\tprofessions = " + luaList(professions) + ",\n")

	crafters := make([]string, len(c.Crafters))
	for i, x := range c.Crafters {
		skills := make([]string, len(x.Skills))
		for j, s := range x.Skills {
			skills[j] = fmt.Sprintf("{ profession = %d, skill = %d, max = %d }", s.Profession, s.Skill, s.Max)
		}
		crafters[i] = fmt.Sprintf("{ slug = %s, name = %s, skills = %s }", luaString(x.Slug), luaString(x.Name), luaList(skills))
	}
	b.WriteString("\t\tcrafters = " + luaList(crafters) + ",\n")

	if len(c.Recipes) == 0 {
		b.WriteString("\t\trecipes = {},\n")
	} else {
		b.WriteString("\t\trecipes = {\n")
		for _, r := range c.Recipes {
			fmt.Fprintf(b, "\t\t\t{ id = %d, profession = %d, name = %s, nameEn = %s, item = %d,\n",
				r.ID, r.Profession, luaString(r.Name), luaString(r.NameEn), r.Item)
			fmt.Fprintf(b, "\t\t\t\tsearch = %s, crafters = %s },\n", luaString(r.Search), luaStrings(r.Crafters))
		}
		b.WriteString("\t\t},\n")
	}
	b.WriteString("\t},\n")
}

// writeOrders writes the orders table of LootSync.lua.
func writeOrders(b *strings.Builder, orders []CraftOrder) {
	if len(orders) == 0 {
		b.WriteString("\torders = {},\n")
		return
	}
	b.WriteString("\torders = {\n")
	for _, o := range orders {
		fmt.Fprintf(b, "\t\t{ id = %d, recipe = %d, name = %s, profession = %d, crafter = %s,\n",
			o.ID, o.Recipe, luaString(o.Name), o.Profession, luaString(o.Crafter))
		fmt.Fprintf(b, "\t\t\tcrafterName = %s, forSlug = %s, forName = %s, note = %s, status = %s,\n",
			luaString(o.CrafterName), luaString(o.ForSlug), luaString(o.ForName), luaString(o.Note), luaString(o.Status))
		fmt.Fprintf(b, "\t\t\tat = %d, updated = %d },\n", o.At, o.Updated)
	}
	b.WriteString("\t},\n")
}
