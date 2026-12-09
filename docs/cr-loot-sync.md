# Chain Reaction loot sync (v1)

Sidekick carries raid loot between the guild site **https://cr.danpiel.net** and the WoW Forever addon
**Chain Reaction Companion** (its loot module, `/cr` in game, `/crl` too; its folder is `ChainReactionCompanion`,
`ChronicleCompanionForever` before the rename, and its SavedVariables global kept the name
`ChronicleCompanionForeverDB`). The guild distributes loot by
**SR > MS+1 > OS**: soft reserves first, then main-spec rolls where each main-spec win adds +1 for the rest
of the raid and the fewest +1 win, then off-spec rolls.

```
cr.danpiel.net ──GET /api/loot/sync──▶ Sidekick ──writes──▶ Interface/AddOns/ChainReactionCompanion/LootSync.lua
               ◀─POST /api/loot/awards─ Sidekick ◀─reads── WTF/Account/*/SavedVariables/ChainReactionCompanion.lua
               ◀─POST /api/loot/raids──
               ◀─POST /api/loot/signups─
```

An addon cannot reach the network. WoW reads the addon's Lua files at login and at every `/reload`, and
writes SavedVariables at `/reload`, logout and exit. So:

- **reserves in**: Sidekick polls the site and rewrites `LootSync.lua`; the loot master types `/reload`
  (or logs in) to load the latest reserves, hard reserves and the raid's awards (for the +1 counts).
- **awards out**: the addon records every award in its SavedVariables; after the next `/reload`, logout or
  exit Sidekick sees the file change and uploads the new, changed or undone awards.
- **raid edits out**: an officer closes or opens a raid's soft reserves, finishes it, or changes its title,
  start or reserves per character on the addon's Raid tab; the addon keeps the edit as pending and Sidekick
  uploads it the same way. After the site took it Sidekick fetches the sync again and writes `LootSync.lua` with
  the changed raid and `uploaded.raids`, so the next `/reload` shows the raid as the site has it.
- **signups out**: a member signs up for a raid in game, with the spec and the soft reserves, on the addon's
  Raid tab. A member has no Sidekick: their addon hands the signup over to an officer's addon in the game
  (addon messages, the addon's own protocol, docs/raid.md of the addon), which keeps it in `loot.Signups`;
  an officer's own signups go there directly. Sidekick uploads them like the raid edits, and `uploaded.signups`
  tells the addon when the site has them.

The feature is separate from Chronicle: its own sign-in, its own server, and none of its data goes into
`ChronicleCompanionForeverDB.collections` (which Sidekick drains to Chronicle).

## Server

Base URL `https://cr.danpiel.net`. Sidekick takes another with `-loot-server` or `CR_LOOT_URL`.
Every API answer is JSON (`Content-Type: application/json`), errors as `{"error": "<code>", "message": "<text>"}`.

### Pairing: OAuth 2.0 device authorization (RFC 8628)

Only the guild master and officers connect a Sidekick: they run the loot.

`POST /api/sidekick/device` form `client_id=chronicle-sidekick`, optional `name` (the computer's name) →

```json
{"device_code": "…", "user_code": "ABCD-EFGH", "verification_uri": "https://cr.danpiel.net/sidekick",
 "verification_uri_complete": "https://cr.danpiel.net/sidekick?code=ABCD-EFGH", "expires_in": 600, "interval": 5}
```

The user opens `verification_uri_complete`, signs in on the site and approves (officers only).

`POST /api/sidekick/token` form `grant_type=urn:ietf:params:oauth:grant-type:device_code`, `device_code`,
`client_id` → `200 {"access_token": "crs_…", "token_type": "Bearer", "name": "<who approved>"}` or `400
{"error": "authorization_pending" | "slow_down" | "access_denied" | "expired_token" | "invalid_grant"}`.
`golang.org/x/oauth2` `Config.DeviceAuth` / `Config.DeviceAccessToken` work against these two endpoints
(`AuthStyleInParams`). The token does not expire; it is revoked on the site or by Sidekick.

With `Authorization: Bearer <token>`:

- `GET /api/sidekick/me` → `{"name": "…", "officer": true, "guild": "Chain Reaction"}`.
- `POST /api/sidekick/revoke` → `204`.

A revoked or unknown token answers `401`; a token whose owner is no longer an officer answers `403` on the
loot endpoints.

### Reserves: `GET /api/loot/sync`

Bearer. Supports `If-None-Match` (the answer carries an `ETag`; `304` when unchanged).

```json
{
  "version": 1,
  "site": "https://cr.danpiel.net",
  "guild": "Chain Reaction",
  "generated": 1764850000,
  "raids": [
    {
      "id": 42, "title": "MC", "zone": 2717, "instance": 409, "zoneName": "Огненные Недра",
      "starts": 1764870000, "status": "locked", "sr": 2,
      "reserves": [{"item": 18814, "name": "Тошка", "slug": "тошка-фамилия"}],
      "hard": [{"item": 17204, "note": "банк гильдии"}],
      "awards": [{"uid": "site-17", "item": 18814, "name": "Тошка", "slug": "тошка-фамилия", "kind": "ms", "at": 1764870000}],
      "signups": [{"name": "Тошка", "slug": "тошка-фамилия", "status": "yes", "role": "healer", "group": 2,
        "spec": "priest_healer"}],
      "declined": [{"name": "Вася", "slug": "вася-фамилия"}],
      "locks": 1764866400,
      "loot": [{"boss": "Magmadar", "items": [18203, 17065]}, {"boss": "С нескольких боссов", "items": [18264]}],
      "items": {"18814": {"name": "Choker of the Fire Lord", "quality": 4}}
    }
  ]
}
```

- `raids`: those not done that start between 3 days ago and 14 days ahead, and done raids that started in
  the last 24 hours; soonest first.
- `zone` is the site's zone (Wowhead's id), `instance` the game's instance id (`GetInstanceInfo()` 8th
  return: MC 409, Onyxia 249, BWL 469, ZG 309, AQ20 509, AQ40 531, Naxxramas 533). WoW Forever's own raids have
  no Wowhead zone: Hyjal Summit is zone 90001 and Barrow Deeps 90002, the site's own ids, and their `instance`
  is 0 until their map ids are known; the addon then matches such a raid by its time alone (within 12 hours).
  The addon's loot window opens by itself only for the master looter in an instance that has a raid here
  (`LootCore.GuildRaid`), unless its settings say otherwise.
- `name` is the character's first name, as the game shows it in rolls and chat; `slug` is the site's
  character key.
- `awards` are the raid's awards on the site, for the +1 counts: `uid` is the addon's when the award came
  from it, `site-<id>` for one an officer entered on the site.
- `signups` are the characters signed up for the raid who come (`status` `yes`) or may come (`maybe`); those who
  said no are left out. Earliest answer first. `name` and `slug` as in `reserves`; `role` is `tank`, `healer` or
  `dps`; `group` is the raid group an officer put the character in, from 1, or 0 for none. The addon invites them
  (`/cr`, the Raid tab). A site from before this field sends no `signups`: Sidekick writes an empty list.
  `spec` is the spec the character comes as, a site spec key (below), or `""` when none was chosen.
- `declined` are the characters who said they cannot come (`no`), earliest first: not to invite, but a member's
  addon shows them their own answer. Absent from older sites: Sidekick writes an empty list.
- `locks` is when the site closes the soft reserves by itself (Unix seconds), `0` for no such time.
- `loot` is the raid's loot list for soft reserves as the raid's page has it, boss by boss in the order of the
  raid: the reservable drops and the items members added, without the ones officers took off the list. An item
  several bosses drop is in a group of its own, `"С нескольких боссов"`, after the bosses; items added by hand
  without a boss are in `"Добавлено вручную"`. Hard-reserved items stay on it (`hard` says which). Absent from
  older sites: Sidekick writes an empty list.
- `items` names the reserved, hard-reserved and awarded items and every item of `loot`, keyed by item id as a
  string.
- Spec keys are the site's (`wow.Spec`, the sims' list), with the role each gives on the site:
  `warrior_dps` (dps), `warrior_protection` (tank), `paladin_holy` (healer), `paladin_protection` (tank),
  `paladin_retribution` (dps), `hunter_dps`, `rogue_dps`, `priest_healer` (healer), `priest_dps`,
  `shaman_elemental`, `shaman_enhancement`, `shaman_restoration` (healer), `mage_dps`, `warlock_dps`,
  `druid_balance`, `druid_feralcat`, `druid_feralbear` (tank), `druid_restoration` (healer); the others dps.

### Awards: `POST /api/loot/awards`

Bearer, officer. JSON body, at most 200 awards:

```json
{"awards": [{"uid": "…", "raid": 42, "zone": 2717, "item": 18814, "itemName": "Choker of the Fire Lord",
  "name": "Тошка", "slug": "", "kind": "ms", "roll": 87, "at": 1764870000, "by": "Данпиэль", "deleted": false}]}
```

→ `200 {"results": [{"uid": "…", "status": "added" | "updated" | "exists" | "deleted" | "rejected", "raid": 42, "error": "…"}]}`,
one result per award, in order.

- The `uid` makes uploads idempotent: an award is inserted once and updated by later uploads of the same
  `uid`; `deleted: true` removes it (an award undone in game). An award entered on the site comes to the game
  as `site-<id>`; the addon only undoes one (`deleted: true`), any other change of it is `rejected`.
- `raid` 0 or unknown: the raid of that `zone` (any zone when 0) whose start is nearest `at`, within 12 hours.
- The character: `slug` when it is on the roster, otherwise the roster character whose first name is `name`
  (case-insensitive); of several, the one signed up for the raid.
- `rejected` is final for that version of the award (no raid, unknown character, bad kind): Sidekick logs it
  and does not send it again until the award changes. Any non-200 answer is retried later.

### Raid edits: `POST /api/loot/raids`

Bearer, officer. JSON body, at most 50 edits:

```json
{"edits": [{"uid": "Player-5826-0A1B2C3D-1764870000-4", "raid": 42, "status": "locked", "title": "MC",
  "starts": 1764870000, "sr": 2, "at": 1764870000, "by": "Данпиэль"}]}
```

→ `200 {"results": [{"uid": "…", "status": "updated" | "unchanged" | "rejected", "raid": 42, "error": "…"}]}`, one
result per edit, in order.

- `raid` is the site's raid id. `status` (`open`, `locked`, `done`), `title`, `starts` (Unix seconds) and `sr`
  (soft reserves per character) are each left out when unchanged; `at` is when the addon last changed the edit,
  `by` the character who made it (the site logs it).
- The site applies an edit whole, by the rules of the raid's page: a known status, a title of 1 to 80
  characters, `sr` 1 to 3, a start within a year of now. `updated` when it changed the raid, `unchanged` when the
  raid already was so, `rejected` with the reason otherwise (unknown raid included). All three are final for that
  version of the edit; any non-200 answer is retried later. The raid's Discord post follows by itself.
- Last writer wins: an edit is applied over what the page changed meanwhile. Reserves opened again after the
  raid's automatic lock time are closed again by the next sync, as on the page; move the start or the lock.
- Under the `loot` switch, like the awards.

### Signups from the game: `POST /api/loot/signups`

Bearer, officer. JSON body, at most 50 signups:

```json
{"signups": [{"uid": "42:Тошка", "raid": 42, "name": "Тошка", "status": "yes", "spec": "priest_healer",
  "reserves": [18814, 17076], "at": 1764870000, "by": "Данпиэль"}]}
```

→ `200 {"results": [{"uid": "42:Тошка", "status": "updated" | "unchanged" | "rejected", "raid": 42, "slug": "тошка-фамилия",
"reserves": [18814], "error": "…"}]}`, one result per signup, in order.

- `uid` is the record's (`<raid>:<name>`); `raid` the site's raid id; `name` the character's first name as the
  game shows it (the sender of the addon message, or the officer); `status` `yes`, `maybe` or `no`; `spec` a spec
  key of the character's class, or absent to keep the one the site has; `reserves` the item ids the character
  wants reserved in that raid, the whole set (`[]` for none), or absent to leave its reserves alone; `at` when the
  member last changed it, `by` the officer whose addon took it (the site logs `игра · <by>`).
- The site finds the character by `name` in the guild roster and applies the signup by the rules of the raid's
  page: the raid not done, the character at the raid level (or signed up already). The spec, when given and of
  the character's class, sets the role. With `no` the site drops the character's reserves in the raid, as the
  page does.
- `reserves` are applied only while the raid's soft reserves are open: the site takes back the character's
  reserves not in the set and adds the new ones in the set's order, up to the raid's `sr`, skipping items not on
  the raid's `loot` list or hard-reserved. `reserves` in the answer is what the character holds after it; `error`
  says what was skipped (the reserves closed, an item not on the list, over the limit), with `status` still
  `updated` or `unchanged` when the signup itself was taken.
- `rejected` with the reason when the signup was not taken (unknown raid or character, the raid done, below the
  raid level, an unknown status). All three are final for that version of the record; any non-200 answer is
  retried later. The raid's Discord post follows by itself.
- Last writer wins against the page and Discord, as with the raid edits.
- Under the `loot` switch, like the awards.

## Files in the game folder

### `Interface/AddOns/ChainReactionCompanion/LootSync.lua` (Sidekick writes)

The addon ships this file as a stub (a comment only) so it is in the TOC. Sidekick overwrites it, in every
configured Forever folder that has the addon's folder (`ChainReactionCompanion`, or `ChronicleCompanionForever`
while the old version is installed; the new name wins when both are there), with the sync answer as one
Lua assignment:

```lua
-- CR Sidekick: Chain Reaction loot from https://cr.danpiel.net. Do not edit: Sidekick rewrites it.
-- sha256:<hex of the canonical raids JSON>
ChronicleLootSync = {
	version = 1,
	site = "https://cr.danpiel.net",
	guild = "Chain Reaction",
	generated = 1764850000,
	raids = {
		{
			id = 42, title = "MC", zone = 2717, instance = 409, zoneName = "Огненные Недра",
			starts = 1764870000, status = "locked", sr = 2,
			reserves = { { item = 18814, name = "Тошка", slug = "тошка-фамилия" } },
			hard = { { item = 17204, note = "банк гильдии" } },
			awards = { { uid = "site-17", item = 18814, name = "Тошка", slug = "тошка-фамилия", kind = "ms", at = 1764870000 } },
			signups = { { name = "Тошка", slug = "тошка-фамилия", status = "yes", role = "healer", group = 2, spec = "priest_healer" } },
			declined = { { name = "Вася", slug = "вася-фамилия" } },
			locks = 1764866400,
			loot = { { boss = "Magmadar", items = { 18203, 17065 } }, { boss = "С нескольких боссов", items = { 18264 } } },
			items = { [18814] = { name = "Choker of the Fire Lord", quality = 4 } },
		},
	},
}
```

- Strings are Lua literals in double quotes: `\\`, `\"`, `\n`, `\r`, other control bytes as `\ddd`; UTF-8
  passes through unchanged. `items` keys are numbers.
- The file is replaced atomically (temporary file in the same folder, then rename) and only when the
  `sha256:` line differs, so an unchanged answer does not touch it.
- An empty `raids` is still written (`raids = {}`): the addon then shows that there is nothing to reserve.
- LF line endings, no BOM.

### `WTF/Account/<account>/SavedVariables/ChainReactionCompanion.lua` (the addon writes)

The game names the file after the addon's folder, so the old version writes `ChronicleCompanionForever.lua`. Sidekick
reads, per account, the file of the installed folder (the new name first), else the other name's. While the game is
closed and the renamed addon is installed, Sidekick copies `ChronicleCompanionForever.lua` and `.lua.bak` to
`ChainReactionCompanion.lua` and `.lua.bak` in every account that has no `ChainReactionCompanion.lua` yet, so the
renamed addon starts with the data the old one saved; the global inside is the same.

The addon keeps its award log in `ChronicleCompanionForeverDB.loot`, outside `collections`:

```lua
ChronicleCompanionForeverDB = {
	["loot"] = {
		["Version"] = 1,
		["Awards"] = {
			{
				["Uid"] = "Player-5826-0A1B2C3D-1764870000-3",
				["Raid"] = 42,
				["Zone"] = 2717,
				["Item"] = 18814,
				["ItemName"] = "Choker of the Fire Lord",
				["Name"] = "Тошка",
				["Slug"] = "тошка-фамилия",
				["Kind"] = "ms",
				["Roll"] = 87,
				["At"] = 1764870000,
				["By"] = "Данпиэль",
				["Changed"] = 1764870000,
			}, -- [1]
		},
	},
}
```

- `Uid` is unique per award; `Raid` and `Zone` are 0 when the addon had no site raid; `Slug` is "" when not
  known; `Kind` is `sr`, `ms` or `os`; `Roll` is 0 without a roll; `At` and `Changed` are Unix seconds.
- `Deleted = true` marks an award undone in game (a tombstone, kept so the site removes it too).
- Other keys of `loot` (settings, counters) are the addon's own; Sidekick ignores them, except `RaidEdits` and
  `Signups`.
- The file is the game's own serialization (`["key"] = value,`, `-- [n]` comments after array items).
  Sidekick only reads it and never writes it.

Sidekick uploads an award when its `Uid` is new to it or its fingerprint (all the fields above) differs
from the last one the site accepted or rejected. It reads every account's file of every configured Forever
folder, so awards of all accounts are uploaded.

The raid edits are next to the awards, one record per raid edited:

```lua
		["RaidEdits"] = {
			{
				["Uid"] = "Player-5826-0A1B2C3D-1764870000-4",
				["Raid"] = 42,
				["Changed"] = 1764870000,
				["By"] = "Данпиэль",
				["Status"] = "locked",
				["Title"] = "MC",
				["Starts"] = 1764870000,
				["SR"] = 2,
			}, -- [1]
		},
```

- `Status`, `Title`, `Starts` and `SR` are each absent when unchanged. A later edit of the same raid before it
  reached the site updates the same record: the same `Uid`, a new `Changed`, the fields merged.
- Sidekick uploads a record when its `Uid` is new or its fingerprint (all its fields) differs from the version
  the site last answered for, from every account's file; records without `Uid` or `Raid` are skipped.
- The addon drops a record once `uploaded.raids` in `LootSync.lua` is at least its `Changed`
  (docs/cr-guild-sync.md, "uploaded"): the site has answered it and the raids in the file show it.

The signups taken in game are next to them, one record per raid and character:

```lua
		["Signups"] = {
			{
				["Uid"] = "42:Тошка",
				["Raid"] = 42,
				["Name"] = "Тошка",
				["Status"] = "yes",
				["Spec"] = "priest_healer",
				["Reserves"] = { 18814, 17076 },
				["At"] = 1764870000,
				["Changed"] = 1764870000,
				["By"] = "Данпиэль",
			}, -- [1]
		},
```

- `Spec` and `Reserves` are each absent when the member left them as they were; an empty `Reserves` (`{}`)
  takes all of the character's reserves back. `At` is when the member made the signup (their addon's time),
  `Changed` when the officer's addon last updated the record, `By` the officer. A newer signup of the same
  character for the same raid replaces the record whole (the same `Uid`, a new `Changed`).
- Sidekick uploads a record when its `Uid` is new or its fingerprint (all its fields) differs from the version
  the site last answered for, from every account's file; records without `Uid`, `Raid` or `Name` are skipped. It
  sends `uid`, `raid`, `name`, `status`, `spec`, `reserves`, `at` and `by`.
- The addon drops a record once `uploaded.signups` in `LootSync.lua` is at least its `Changed`, as with the raid
  edits.
