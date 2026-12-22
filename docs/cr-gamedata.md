# Game data: the addon's observations, through Sidekick, into the LibForever* libraries

Chain Reaction Companion records what players see in WoW Forever that the LibForever* libraries
(LibForeverLoot, LibForeverFactions, LibForeverProfessions) are built from: loot windows and kills,
bosses, creatures and where they are, vendors and their prices, trainers, quest givers, quest turn-ins
and the reputation they pay, recipes as the profession window shows them, and items. CR Sidekick
uploads it to the guild site cr.danpiel.net, which keeps it as a staging database and serves the merged
data as a public export. dLootTable's data build (`tools/fetch_sources.sh`, `tools/build_data.py`),
which the three libraries' `update.yml` runs three times a day, reads that export beside EG Link's;
a new release of a library then updates foreverdata.danpiel.net and the public datasets by itself.

```
game (addon) ──SavedVariables──> Sidekick ──POST /api/gamedata──> cr.danpiel.net (SQLite: one snapshot per contributor)
                                                                         │ merged on demand
LibForever* update.yml ── fetch_sources.sh: GET /api/gamedata/export.tar.gz ─┘ ──> build_data.py ──> release
```

The format follows EG Link's datasets (its `DATASETS.md`), so the build reads both with the same code:
the same file layout, the same keys and the same fields where both have one. What is ours alone is
marked below. Everything is MIT, like the libraries' data: the switch in Sidekick says so.

## Only WoW Forever's data

Data from any other game, server or client must never reach the libraries. Four gates, each on its own
enough to stop the usual cases:

1. **Addon.** It records only on a WoW Forever client: `select(4, GetBuildInfo())` between 16000 and
   16999 and the version `1.<minor>.<patch>` (its `## Interface: 16001` already keeps other clients
   from loading it, unless "load out of date addons" is on). Each bucket says the client's build,
   interface, locale, realm, region and portal it was recorded on; a new build, locale or realm starts a
   new bucket, so data never mixes across them.
2. **Sidekick.** It reads the game data only of installs whose `.flavor.info` names the product `wowf`
   and whose `.build.info` (in the flavor folder or its parent) has an active `wowf` row with a version
   (`wowdir.ForeverVersion`), and sends with each bucket that install's product and version. A bucket
   whose build is not `N.N.N.N`, is newer than the install's version or of another major version, or
   whose interface is not 16000–16999, is not sent; the log says which and why, once a run.
3. **Site.** It takes a bucket only when the product is `wowf`, the interface 16000–16999, the build and
   the install's version look like `1.N.N.N` and agree, the locale is one of the game's eleven, and the
   token is a connected Sidekick's, which only the guild's officers have. The build must be one
   wago.tools lists for `wowf` (read once a day): a bucket of a build it doesn't list, or while the list
   can't be read, is kept but left out of the export until it is listed. WoW Forever is one world with no
   realms: the addon always sends `Forever` (up to 1.21.1 it took the character's surname for a realm, so older
   buckets carry one per surname). The realm is checked only against `GAMEDATA_REALMS`
   when that is set: a bucket of another realm is then refused (the owners'
   `/tools` page lists the last refusals). Each record is checked too: IDs whole numbers 1–2^31, counts whole and not negative,
   positions in range, texts at most 200 characters; a record that fails is dropped, not the bucket.
4. **Build.** `build_data.py` reads the export's builds only when wago.tools lists them for `wowf`, and
   only what the client build's tables and the server's hotfixes know (items, spells, encounters, maps).
   A boss only this source has seen needs two contributors or two kills. Each release is then checked
   against WoW Forever's own tables, as before.

## Recheck counters

The same observation made again is never a second record: it raises the record's counter. Every record
has `seen`, how many times it was observed (a loot source's windows, a vendor's visits, a recipe's
reads, a turn-in's repeats), and in the export also `sources`, how many contributors (a game account on
one computer, as EG Link counts them) observed it. Values that can disagree keep a counter per value, so
a disagreement shows and the build takes the value seen most often: prices per standing
(`prices[standing][copper]`), a recipe's reagents (`reagentVariants[signature]`), a creature's levels
(`levels[level]`), a recipe's colour at a skill rank (`difficulty[rank][colour]`). Positions closer than
5 yards (0.005 of a map's width where there are no yards) are one position with a count `n`.
`first` and `last` (unix seconds, the export: `firstSeen`, `lastSeen` days) date each record.

## In the game: `ChainReactionCompanionGameData`

The addon's second SavedVariables global, in the same file as `ChainReactionCompanionDB`
(`WTF/Account/<account>/SavedVariables/ChainReactionCompanion.lua`). It holds running totals: Sidekick
always sends a bucket whole, and the site replaces that contributor's earlier copy of it.

```lua
ChainReactionCompanionGameData = {
	format = 1,
	buckets = {
		{
			build = "1.60.1.71542", interface = 16001, locale = "ruRU", realm = "Forever",
			region = 3, portal = "eu", project = 14, first = 1797400000, last = 1797460000, axes = 1,
			loot = { ... }, creatures = { ... }, encounters = { ... }, npcs = { ... },
			vendors = { ... }, trainers = { ... }, turn_ins = { ... }, recipes = { ... }, items = { ... },
		},
	},
}
```

At most six buckets are kept; when a seventh starts, the one with the oldest `last` goes. A bucket is
capped at 20000 records in all (a new record is then not added; counters of existing ones still rise).
It records only where a connected Sidekick wrote LootSync.lua (`ChainReactionLootSync.version == 1`; the
release's copy is empty, so a game without Sidekick keeps nothing it could not send) and its switch is on:
`ChainReactionLootSync.features.gamedata ~= false` (one without the switch counts as on). Nothing names a character or a player: no
names, no GUIDs, no guild; a turn-in says only the character's level, race and side.

Integer keys are numbers in Lua (`items = { [2589] = {...} }`) and become strings in JSON. Positions are
`{ instance, uiMap, mapX, mapY, worldX, worldY, n }` as EG Link has them: `mapX`, `mapY` 0–1 on `uiMap`
(4 decimals), `worldX` (north), `worldY` (west) yards on `instance` (1 decimal; `UnitPosition` gives them in this
order; a bucket without `axes = 1`, from an addon up to 1.21.0, has the two the other way round, and the addon and the
site turn it once),
each part left out when the game won't give it (inside instances `uiMap` often). At most 20 positions a
record; a further one adds to the count of the nearest.

### loot (EG Link's `loot`)

- `sources[key]`: keys as EG Link's: `npc:<id>` a corpse, `npc:<id>|spell:<id>` skinning, mining or
  herb gathering a corpse and pick pocket, `object:<id>|spell:<id>` a node or chest opened with that
  spell (`object:<id>` when no spell was seen), `fishing:<uiMap>`, `item:<id>` a container opened from
  the bags; then `|quest` when the creature was tied to one of the character's quests
  (`C_QuestLog.UnitIsRelatedToActiveQuest`, only when the corpse is a unit the game names), and `|group`
  in a group. Each: `windows`, `items[itemId] = { drops, quantity }`, `currencies[currencyId] = { drops,
  quantity }`, `coins` (windows with money), `copper` (money, solo windows only), `positions`, `first`,
  `last`. The loot window's sources come from `GetLootSourceInfo(slot)` (GUIDs: `Creature-0-…-<npcId>-…`,
  `GameObject-…-<objectId>-…`); a window with several sources counts once for each, its items for the
  source the slot names. A GUID the game keeps secret (`issecretvalue`) counts nothing.
- `kills[key]`, keyed as the corpse (`npc:<id>`, `|group` in a group): `deaths`, `empty`, `unknown`,
  `levels[level]`. The combat log is closed to addons on WoW Forever, so a death is counted when a
  creature the player could see as a unit (target, mouseover, focus, nameplates) is dead
  (`UnitIsDead`), not tapped by others (`UnitIsTapDenied` false), once per GUID. A second later
  `CanLootUnit(guid)` says whether it has loot: `false` adds to `empty`, no answer to `unknown`.

`seen` is `windows` here; the export adds `chance` as EG Link computes it.

### creatures (EG Link's `creatures`, the addon's recorder part)

`creatures[npcId]`: `name`, `seen` (spawns seen: GUIDs, once a session each), `levels[level]`,
`classifications[c]` (`UnitClassification`: normal, elite, rare, rareelite, worldboss, counted),
`reactions[side][reaction]` (`UnitReaction(unit, "player")` by the player's side, counted), `deaths`,
`positions` (where the player stood when it was looted, else when it died), `rep[race][factionId][change]`
(kills that paid that reputation, counted only when nothing else paid within the same two seconds;
race is `UnitRace("player")`'s second value), `displays[displayId]` (the CreatureDisplayInfo ID of the
look the game showed for it, up to three spawns a session, counted; from 1.21.0), `first`, `last`.

### encounters (EG Link's `encounters`)

`encounters[encounterId]` from `ENCOUNTER_START` and `ENCOUNTER_END`: `name`, `map` (the 8th value of
`GetInstanceInfo()`), `pulls`, `kills`, `difficulties[difficultyId]` (pulls), `bosses` (the creature IDs
of `boss1`–`boss5` during the fight, a list without repeats), `displays[displayId]` (the looks of boss
frames whose creature the game keeps secret, once a pull; from 1.21.0), `positions` (where the pull began),
`first`, `last`.

### npcs (EG Link's `npcs`)

- `npcs[npcId]` and `objects[objectId]`, everyone and everything the player opened a window at
  (`GOSSIP_SHOW`, `QUEST_GREETING`, `QUEST_DETAIL`, `QUEST_PROGRESS`, `QUEST_COMPLETE`, `MERCHANT_SHOW`,
  `TRAINER_SHOW`, `TAXIMAP_OPENED`, `BANKFRAME_OPENED`; the unit `npc`): `name`, `side` (`Alliance`,
  `Horde`; left out when the game says neither), `levels[level]`, `windows`, `interactions[kind]`
  (counted: `Gossip`, `QuestGiver`, `Merchant`, `Trainer`, `TaxiNode`, `Banker`), `offers[questId] = {
  title, level, seen }`, `takes[questId] = { title, level, seen }`, `positions`, `first`, `last`.
- `hidden[questId] = { offers = { [instance] = n }, takes = { [instance] = n } }`: a quest offered or
  taken inside an instance where the game hides who (no NPC ID).

The export turns `interactions` into EG Link's list and keeps the counts as `interactionCounts`.

### vendors (EG Link's `vendors`)

`vendors[npcId]`: `name`, `repairs` (`CanMerchantRepair`), `visits`, `positions`, `first`, `last`, and
`entries["item:<id>"]` (`currency:<id>` for a currency; `#2`, `#3` for the same thing listed twice):
`itemId` or `currencyId`, `name`, `stack`, `limited` and `stockMax` (limited stock), `costItems`
(`{ itemId or currencyId, name, amount }`, from `GetMerchantItemCostItem`), `prices[standing][copper]`
(counted; standing is `UnitReaction("npc", "player")`, 4 Neutral to 8 Exalted), `usable` (counted
`true`/`false`: what `C_MerchantFrame.GetItemInfo` said), `seen`. The export adds EG Link's
`costs[standing]`: the price seen most often at that standing (a tie: the higher, as discounts only
lower a price).

### trainers (EG Link's `trainers`)

`trainers[npcId]`: `name`, `positions`, `first`, `last`, `services[spellId]`: `spellId` (from the
service's tooltip, `C_TooltipInfo.GetTrainerService`; a service whose spell can't be told is left out),
`name`, `rankText`, `icon`, `level` (`GetTrainerServiceLevelReq`), `skillName` and `skillRank`
(`GetTrainerServiceSkillReq`; ours: EG Link has the skill's ID), `itemId` (what it makes,
`GetTrainerServiceItemLink`), `prices[standing][copper]` (counted), `seen`. The export adds `costs`.

### turn_ins (EG Link's `turn_ins`)

`quests[questId]`: a list of distinct observations, each `{ level, race, faction, xp, money, rep =
{ { factionId, change } }, repFrom = "comparison", seen }`. `QUEST_TURNED_IN` gives the quest, XP and
money; the reputation is what `C_Reputation`'s factions gained between the quest window and the first
`UPDATE_FACTION` up to two seconds after the turn-in. An observation the same in every field raises
`seen`. At most 20 a quest (the least seen goes).

### recipes (ours)

`recipes[recipeId]` (the spell ID), read in the profession window (`TRADE_SKILL_SHOW`,
`TRADE_SKILL_LIST_UPDATE`, `C_TradeSkillUI.GetAllRecipeIDs`, `GetRecipeInfo`, `GetRecipeSchematic`):
`name`, `skillLine` (`C_TradeSkillUI.GetTradeSkillLineForRecipe` or the profession's), `item` (what it
makes), `made = { min, max }`, `reagentVariants[signature] = seen` (`signature` is
`<itemId>x<count>,...` by item ID), `difficulty[rank][colour]` (counted; `rank` the profession's skill
then, `colour` one of `optimal`, `medium`, `easy`, `trivial`), `learned` (counted `true`/`false`),
`seen`, `first`, `last`. Read at most once a minute a profession. The export adds `reagents` (the
signature seen most often, as `{ itemId: count }`).

### items (ours)

`items[itemId]`, every item met in a loot window, at a vendor or trainer, in a recipe: `name`, `quality`,
`itemLevel`, `minLevel`, `classId`, `subclassId`, `equipLoc`, `sellPrice`, `seen` (`C_Item.GetItemInfo`
once it is cached).

## Sidekick to the site

`POST /api/gamedata`, the Sidekick's Bearer token, `Content-Type: application/json`,
`Content-Encoding: gzip`, one bucket a request:

```json
{
  "format": 1,
  "account": "3f2a…",
  "install": { "product": "wowf", "version": "1.60.1.71542" },
  "addon": "1.15.0",
  "bucket": { "axes": 1, "build": "1.60.1.71542", "first": 1797400000, "interface": 16001, "last": 1797460000,
              "locale": "ruRU", "portal": "eu", "project": 14, "realm": "Forever", "region": 3 },
  "datasets": { "loot": { … }, "creatures": { … }, "…": { … } }
}
```

- `format` is `ChainReactionCompanionGameData.format` as saved (a file without it sends nothing), `addon`
  the installed addon's `## Version` (`""` when its toc has none).
- `bucket` holds the bucket's values that are not tables, `datasets` its tables, whatever their names: a
  new dataset of the addon goes up without a new Sidekick. The JSON is compact and every object's keys
  are sorted (numbers by value, then `false`, `true`, then strings by bytes), so the same data is always
  the same bytes although WoW writes a table's keys in no fixed order. A table whose keys are exactly
  1…n is an array, any other an object whose keys are strings (`[2589]` is `"2589"`, `[true]` is
  `"true"`); an empty table is `{}`; NaN and infinities are `null`; bytes that are not UTF-8 become
  U+FFFD. A bucket whose tables are all empty is not sent.
- `account` is the first 16 hex digits of SHA-256 of the install folder and the account folder's name
  (`<installDir>|<account>`, lower-cased on Windows, whose file system ignores case), so the site tells
  contributors apart without learning who they are.
- Sidekick sends a bucket when the SHA-256 of its JSON as sent differs from the one the site last
  answered for, and at most once every ten minutes per bucket, counted from the last try (whatever the
  answer). As the JSON carries the install's and the addon's versions, a game patch or an addon update
  sends each bucket once more. The ledger is kept with the other uploads' (`state.json`,
  `cr_loot_sent`): `gamedata:<account>|<build>|<locale>|<realm>|<portal>` → `<sha256> <unix time>`; a
  bucket the addon dropped leaves it.
- Sidekick reads the file again when it changes, or when the install's version or the addon's changes.
  A 20 MB SavedVariables file takes about a tenth of a second to parse and as long to turn into JSON
  (`TestGameDataLargeSavedVariables`). An upload may take up to five minutes.
- Its switch is **Game data** on the Guild sync page, on by default (also for settings from before it:
  Sidekick keeps the switches that are off); off, Sidekick writes `features.gamedata = false` into
  LootSync.lua (the addon then stops recording) and sends nothing. The switch's status line shows when
  the site last stored a bucket and how many records it counted.
- Game data goes with the guild sync's sign-in, which only the guild master and officers have
  (docs/cr-loot-sync.md): only their Sidekicks send it.
- The answer: `200 {"status": "stored" | "unchanged", "records": n, "dropped": n}`; `422 {"error":
  "rejected", "reason": "…"}` for a bucket the site refuses, and `413` over 8 MiB gzipped or 64 MiB
  unpacked: Sidekick logs it and does not send that bucket again until it changes (it does not send a
  body over those limits at all); `401`, `403` end the pass as on the other endpoints; `404` when the
  site has no such endpoint yet: Sidekick tries again an hour later, and shows no error. Any other
  failure (no connection, 5xx) shows on the switch and ends the pass's game data uploads; each bucket
  waits its ten minutes.

## The site's staging database and export

- Table `gamedata_buckets`: the newest copy of each contributor's bucket, keyed by contributor (the
  first 16 hex digits of SHA-256 of the token owner's sign-in ID and `account`, so a new token of the same
  person and account is the same contributor), product, build, locale and realm; with the token's owner (only for the
  owners' `/tools` page), the versions, `first`, `last`, when it came, its SHA-256, the build's check
  (`ok`: wago.tools lists it, `pending`) and the checked datasets (gzipped JSON). `gamedata_rejects` keeps the last 200
  refusals.
- `GET /api/gamedata/export.tar.gz` (public, no key): `data/index.json` and
  `data/<product>/<build>/<dataset>.json`, laid out as EG Link's output, every contributor's bucket of a
  build merged into one file per dataset. Worked out again only when a bucket changed (ETag), at most
  every five minutes. `GET /api/gamedata/index.json` is the index alone.
- Each file starts with `meta`: `dataset`, `product`, `clientBuild`, `schemaVersion` (1), `sources`,
  `collectedOn { first, last }` (days), `license` (`MIT`), `attribution` ("Chain Reaction's players,
  through CR Sidekick and cr.danpiel.net").
- Merging: counts add up; `sources` counts the contributors that have the record; facts (a name, a
  level, a title) take the newest bucket's value; sets join; positions merge by the 5-yard rule. A `name`
  is English: only buckets of `enUS` and `enGB` clients give `name`, the others give `names[locale]`.
