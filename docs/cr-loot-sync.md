# Chain Reaction loot sync (v1)

Sidekick carries raid loot between the guild site **https://cr.danpiel.net** and the WoW Forever addon
**Chain Reaction Companion** (its loot module, `/cr` in game, `/crl` too; its folder is `ChainReactionCompanion`,
`ChronicleCompanionForever` before the rename, and its SavedVariables global kept the name
`ChainReactionCompanionDB`). The guild distributes loot by
**SR > MS+1 > OS**: soft reserves first, then main-spec rolls where each main-spec win adds +1 for the rest
of the raid and the fewest +1 win, then off-spec rolls.

```
cr.danpiel.net ──GET /api/loot/sync──▶ Sidekick ──writes──▶ Interface/AddOns/ChainReactionCompanion/LootSync.lua
               ◀─POST /api/loot/awards─ Sidekick ◀─reads── WTF/Account/*/SavedVariables/ChainReactionCompanion.lua
               ◀─POST /api/loot/raids──
               ◀─POST /api/loot/signups─
               ◀─POST /api/loot/orders──
               ◀─POST /api/loot/kills───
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
  A random from outside the guild has no addon of the guild's: they tell the master looter or an officer the item,
  and the officer enters it on the addon's Raid tab ("SR рандомов") or with `/cr guest`. Such a record is a
  guest's (`Guest`), goes up the same way and is a guest of the raid on the site (below).
- **craft orders in, out**: the site's crafts catalog (the recipes the guild's characters know and who knows
  them) and the guild's craft orders come with the sync and go into `LootSync.lua` (`crafts`, `orders`). A
  member orders a recipe from a guild crafter, and a crafter accepts, makes or declines an order, in game; as
  with the signups the member's addon whispers an officer's addon, which keeps the record in `loot.Orders`.
  Sidekick uploads the records like the signups, and `uploaded.orders` tells the addon when the site has them.
  In game an order is always for the character that sends it.
- **boss kills out**: an officer's addon records every boss kill it sees in a guild raid in `loot.Kills`, and adds
  the lockout's details (the boss's place in it, the number of bosses, the reset) once the client's raid info has
  them. Sidekick uploads the kills like the signups, and again when the details come; `uploaded.kills` tells the
  addon when the site has them. The site leaves the bosses killed earlier in the weekly lockout off the loot lists
  of the later raids of that lockout ("Boss kills" below).

The feature is separate from Chronicle: its own sign-in, its own server, and none of its data goes into
`ChainReactionCompanionDB.collections` (which Sidekick drains to Chronicle).

### The cooldown between changes

Soft reserves change until the raid's reserves close, at most once every **30 seconds**: an item goes into a
free reserve at any time, but taking a reserve back or swapping it for another waits 30 seconds after the
character's last change of its reserves, wherever that was made: the raid's page, the Discord poll or a signup from
the game. Officers managing the raid (their tab on the site, the raid edits) neither wait nor count. The site keeps
each character's last change and sends it as `signups[].srChanged`; the officer's addon hands it on to the member's
addon, which shows the time left and refuses a change too early. The officer's addon refuses such a signup too,
and the site checks it once more when the signup arrives (`POST /api/loot/signups`). The 30 seconds are fixed on
both sides (`raidsr.Cooldown` on the site, `SR_COOLDOWN` in the addon's `SignupCore.lua`).

## Server

Base URL `https://cr.danpiel.net`. Sidekick takes another with `-loot-server` or `CR_LOOT_URL`.
Every API answer is JSON (`Content-Type: application/json`), errors as `{"error": "<code>", "message": "<text>"}`.

### Pairing: OAuth 2.0 device authorization (RFC 8628)

Any guild member connects a Sidekick; what it does follows its owner at each request. The guild master's and
officers' does everything here. A member's who is not an officer (`GET /api/sidekick/me` says `"member": true,
"officer": false, "role": "member"`) reads the raids and their reserves (`GET /api/loot/sync`, into `LootSync.lua`
for signing up and SR in game) and uploads game data (`POST /api/gamedata`); Sidekick then skips every other
upload, and writes `features` with `roster`, `bank` and `calendar` false so the member's addon does not record the
guild's data. The site answers those uploads 403 `not_officer`, and a token of someone who left the guild 403
`not_member` everywhere (Sidekick 0.37.0 and newer; older ones stop at `"officer": false`).

`POST /api/sidekick/device` form `client_id=cr-sidekick`, optional `name` (the computer's name) →

```json
{"device_code": "…", "user_code": "ABCD-EFGH", "verification_uri": "https://cr.danpiel.net/sidekick",
 "verification_uri_complete": "https://cr.danpiel.net/sidekick?code=ABCD-EFGH", "expires_in": 600, "interval": 5}
```

The user opens `verification_uri_complete`, signs in on the site and approves (any guild member).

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

Every call carries the `User-Agent` `CRSidekick/<version> (<os>; <arch>) ChainReactionCompanion/<version>`:
Sidekick's version (none for a development build), and the addon's `## Version` in the first Forever install that has
it, with the comment `(dev)` for a development copy (a link or a git checkout) and no version when no install has the
addon. The site keeps the last one per token for its owners' overview of who runs what (`/tools`); before 0.34.0
Sidekick sent `ChronicleSidekick/<version>` alone.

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
        "spec": "priest_healer", "srChanged": 1764860000}],
      "declined": [{"name": "Вася", "slug": "вася-фамилия"}],
      "locks": 1764866400,
      "loot": [{"boss": "Magmadar", "items": [18203, 17065]}, {"boss": "С нескольких боссов", "items": [18264]}],
      "items": {"18814": {"name": "Choker of the Fire Lord", "quality": 4}}
    }
  ],
  "crafts": {
    "professions": [{"id": 197, "name": "Портняжное дело"}],
    "crafters": [{"slug": "danpiel-evergrowing", "name": "Danpiel",
      "skills": [{"profession": 197, "skill": 260, "max": 300}]}],
    "recipes": [{"id": 99903, "profession": 197, "name": "Плащ из рунной ткани", "nameEn": "Runecloth Cloak",
      "item": 13860, "search": "плащ из рунной ткани runecloth cloak", "crafters": ["danpiel-evergrowing"]}]
  },
  "orders": [{"id": 42, "recipe": 99903, "name": "Плащ из рунной ткани", "profession": 197,
    "crafter": "danpiel-evergrowing", "crafterName": "Danpiel", "forSlug": "тошка-фамилия", "forName": "Тошка",
    "note": "к пятнице", "status": "open", "at": 1764870000, "updated": 1764870000}]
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
  `srChanged` is when the character last changed its own soft reserves in the raid (Unix seconds), `0` for never
  (an older site sends none: Sidekick writes `0`). See "The cooldown between changes" below.
  `guest` is `true` for a random from outside the guild an officer signed up in game ("Signups from the game"
  below), absent for everyone else; Sidekick writes `guest = true` at the end of such an entry only. Its `name` is
  the one the officer gave, its `slug` the name's.
- `declined` are the characters who said they cannot come (`no`), earliest first: not to invite, but a member's
  addon shows them their own answer. Absent from older sites: Sidekick writes an empty list.
- `locks` is when the site closes the soft reserves by itself (Unix seconds), `0` for no such time.
- `loot` is the raid's loot list for soft reserves as the raid's page has it, boss by boss in the order of the
  raid: the reservable drops and the items members added, without the ones officers took off the list. Bosses go by
  their Russian names (the game client's) where the site knows them, the closed classic raids' by their English ones.
  An item several bosses drop is in a group of its own, `"С нескольких боссов"`, after the bosses; items added by hand
  without a boss are in `"Добавлено вручную"`. Hard-reserved items stay on it (`hard` says which). Absent from
  older sites: Sidekick writes an empty list.
- `items` names the reserved, hard-reserved and awarded items and every item of `loot`, keyed by item id as a
  string.
- Spec keys are the site's (`wow.Spec`, the sims' list), with the role each gives on the site:
  `warrior_dps` (dps), `warrior_protection` (tank), `paladin_holy` (healer), `paladin_protection` (tank),
  `paladin_retribution` (dps), `hunter_dps`, `rogue_dps`, `priest_healer` (healer), `priest_dps`,
  `shaman_elemental`, `shaman_enhancement`, `shaman_restoration` (healer), `mage_dps`, `warlock_dps`,
  `druid_balance`, `druid_feralcat`, `druid_feralbear` (tank), `druid_restoration` (healer); the others dps.
- `crafts.recipes` is every recipe a guild character knows (the site's crafts catalog), ordered by `name`: `name`
  is Russian when the Armory has it, else English, `nameEn` English, `item` the item it makes (0 when not known),
  `search` the lowercased `name` and `nameEn` joined by a space (Go lowercases Cyrillic, Lua cannot), `crafters`
  the slugs of the characters who know it, best skill first. `crafts.crafters` is each character named in some
  recipe's `crafters`, with its game first name and its professions' skill; `crafts.professions` the id and
  Russian name of every profession used. A site from before craft orders sends no `crafts`: Sidekick writes the
  empty catalog.
- `orders` are the guild's craft orders that are active (`open`, `accepted`) or changed in the last 7 days,
  newest first; `status` is `open`, `accepted`, `done`, `declined` or `cancelled`. `forSlug` and `forName` are the
  character the order is for (in game: the one who asked), `crafter` and `crafterName` the one asked to make it;
  `name` is the recipe's name, `at` when the order was made, `updated` when it last changed. Absent from older
  sites: Sidekick writes an empty list.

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
- The cooldown between changes holds here too, counted from `at` (a time ahead of the site's clock counts as now):
  a set that takes back one of the reserves the character holds within 30 seconds of its last change (on the
  page, in Discord or an earlier signup from the game) changes no reserve, and `error` says so (`SR меняют не
  чаще раза в 30 секунд: …`). A set that only fills free reserves is taken at any time. A change taken notes `at`
  as the last one; an earlier `at` than the one kept leaves it.
- Last writer wins against the page and Discord, as with the raid edits.
- Under the `loot` switch, like the awards.

**A random's signup.** A character from outside the guild (a random) has no addon of the guild's to sign up with:
they tell the master looter or an officer the item, and the officer enters it in the addon. Such a signup carries
`"guest": true` and, when the officer's game showed it, `"class"`, the class as the game names it (`UnitClass`'s
second value: `WARRIOR`, `PALADIN`, `HUNTER`, `ROGUE`, `PRIEST`, `SHAMAN`, `MAGE`, `WARLOCK`, `DRUID`):

```json
{"signups": [{"uid": "42:Тошка", "raid": 42, "name": "Тошка", "status": "yes", "reserves": [18814],
  "at": 1764870000, "by": "Данпиэль", "guest": true, "class": "WARRIOR"}]}
```

- `name` is the random's first name as the officer typed it; the site writes it the game's way (the first letter
  capital, the rest small), its slug is the name's (`"тошка"`), and it becomes a guest of the raid: signed up with
  the answer given, at the raid level, named so on the raid's page (with a «гость» chip), in its Discord post and in
  the sync (`signups[].guest`). A random is not the guild's: the guild's attendance leaves them out.
- A name of the guild roster, by slug or first name, is `rejected` (`… в гильдии: резервы он выбирает сам`): members
  choose their reserves themselves, and the game tells characters apart by first name alone.
- `reserves` are an officer's entry: taken while the raid is not done, the soft reserves closed too (randoms join at
  the raid's start, after they close), with no cooldown, and not counted as the character's own change. The raid's
  `sr`, the hard reserves and the `loot` list hold as for anyone.
- An award from the addon to the random's name (`POST /api/loot/awards`) goes to the guest: the raid's guests count
  with the roster there, and of a member and a guest by the same first name, the one signed up for the raid wins.

### Craft orders from the game: `POST /api/loot/orders`

Bearer, officer. JSON body, at most 50 records:

```json
{"orders": [
  {"uid": "o:Тошка:1764870000", "kind": "new", "name": "Тошка", "recipe": 99903, "crafter": "danpiel-evergrowing",
   "note": "к пятнице", "at": 1764870000, "by": "Данпиэль"},
  {"uid": "m:42:Danpiel", "kind": "move", "name": "Danpiel", "order": 42, "status": "accepted",
   "at": 1764870100, "by": "Данпиэль"}
]}
```

→ `200 {"results": [{"uid": "o:Тошка:1764870000", "status": "created", "order": 43},
{"uid": "m:42:Danpiel", "status": "updated", "order": 42}]}`, one result per record, in order.

- In game a player is a character: an order is always for the character that sends it (`name`, the sender of the
  addon message), and only the crafter character itself answers it, only the asking character cancels it.
  `kind` `new`: `recipe` the site's recipe id, `crafter` the crafter's slug, `note` at most 100 characters (left
  out when empty). `kind` `move`: `order` the site's order id, `status` `accepted`, `done` or `declined` (sent by
  the crafter character) or `cancelled` (sent by the asking character). Only the fields of the record's `kind`
  are sent.
- `status` of a result: `created` (a new order), `updated` (an answer applied), `unchanged` (the same order is
  already active, a retry, or the order is already in that status), `rejected` with `error` (unknown character,
  recipe or order; the crafter does not know the recipe; ordering from one's own character; too many active
  orders; not the crafter or not the asker; a move the order's status does not allow). All four are final for
  that version of the record; any other answer is retried later.
- The site finds the characters by first name in the guild roster, as with the signups; the order is for the
  asking character; its account is the Battle.net account that character is on when the site knows it. The
  Discord messages follow as for orders made on the site.
- After the site created or changed an order Sidekick fetches the sync again, so `LootSync.lua` shows it before
  `uploaded.orders` tells the addon the site has it.
- A site from before craft orders answers `404` (or `405`) to this endpoint. Sidekick then logs it once, leaves
  the records unanswered (nothing goes into its ledger and `uploaded.orders` stays), does not count it as an error
  of the sync, and tries again on the next pass.
- Under the `loot` switch, like the awards.

### Boss kills: `POST /api/loot/kills`

Bearer, officer. JSON body, at most 50 kills:

```json
{"kills": [{"uid": "k:42:664", "raid": 42, "instance": 409, "zone": "Огненные Недра", "encounter": 664,
  "name": "Магмадар", "at": 1764870900, "by": "Данпиэль", "index": 2, "count": 10, "resets": 1765335600,
  "group": "Данпиэль Вечнорастущий:DRUID;Тошка:MAGE", "lockout": "1236"}]}
```

→ `200 {"results": [{"uid": "k:42:664", "status": "added" | "updated" | "unchanged" | "rejected", "raid": 42,
"error": "…"}]}`, one result per kill, in order.

- `uid` is the record's (`k:<raid>:<encounter>`): one per boss and site raid, the same on every officer's addon, so
  several officers who saw the same kill send the same kill. `raid` is the site's raid id the kill was in;
  `instance` the game's instance id (as `instance` in the sync answer), `zone` the instance's name as the officer's
  client shows it; `encounter` the game's encounter id, `name` the boss's name as the client shows it; `at` when
  the boss died (Unix seconds), `by` the officer whose addon saw it.
- `index`, `count` and `resets` come from the client's raid info, which refreshes only some time after the kill:
  the boss's place in the lockout, the number of bosses the lockout has, and when it resets (Unix seconds). Each is
  left out while the addon does not know it (a site takes a `0` the same way); the addon fills them in on the same
  record later, and Sidekick then sends the kill again with them.
- `group` is who was there when the boss died (addon 1.22.0, Sidekick 0.40.0 and newer; left out otherwise): the
  members of the officer's group online and near, or in the instance by the raid's list, as `Name Surname:CLASS`
  joined by `;` (the surname when the client tells it, the class token or nothing). The site shows from it who was in
  the raid beside who signed up, and counts the attendance by it; a kill sent without a `group` takes none away.
- `lockout` is the number of the lockout the kill is in, as the game's raid info has it (addon 2.1.2, Sidekick 0.41.2
  and newer; left out otherwise, and until the game tells it): a text, `"<high half>:<low half>"` when the number has
  two halves. The raids of a zone in one week that share it went on in one lockout; without it the site tells them by
  who was there. A kill sent without a `lockout` takes none away.
- `status` of a result: `added` (a kill new to the site), `updated` (the site had the kill and changed it, the
  details filled in for one), `unchanged` (the site had it so already, from this officer or another), `rejected`
  with the reason in `error` (an unknown raid, for one). All four are final for that version of the kill: Sidekick
  sends it again only when the record changes. A rejected kill is logged and notified, as a rejected signup. Any
  other answer is retried later.
- The site uses the kills, together with the loot given out and the officers' marks on the raid's page, to know
  which bosses of a raid's weekly lockout were killed before it: a later raid of the same lockout leaves those
  bosses' loot off its `loot` list for soft reserves (and so off the reserves the game and the page offer), until
  the lockout's reset (`resets`, from the game).
  The site knows a kill's boss by an officer's choice on the raid's page, by `name` (its English or its Russian
  name, so English and Russian clients alike), as the zone's only boss, or by `index` when `count` is the zone's
  number of bosses.
- After the site added or updated a kill Sidekick fetches the sync again, so `LootSync.lua` shows the raids' loot
  lists without the dead bosses before `uploaded.kills` tells the addon the site has the kill.
- A site from before boss kills answers `404` (or `405`) to this endpoint: Sidekick logs it once, leaves the kills
  unanswered (nothing goes into its ledger and `uploaded.kills` stays), does not count it as an error of the sync,
  and tries again on the next pass, as with the craft orders.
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
ChainReactionLootSync = {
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
			signups = { { name = "Тошка", slug = "тошка-фамилия", status = "yes", role = "healer", group = 2, spec = "priest_healer", srChanged = 1764860000 } },
			declined = { { name = "Вася", slug = "вася-фамилия" } },
			locks = 1764866400,
			loot = { { boss = "Magmadar", items = { 18203, 17065 } }, { boss = "С нескольких боссов", items = { 18264 } } },
			items = { [18814] = { name = "Choker of the Fire Lord", quality = 4 } },
		},
	},
	crafts = {
		professions = { { id = 197, name = "Портняжное дело" } },
		crafters = { { slug = "danpiel-evergrowing", name = "Danpiel", skills = { { profession = 197, skill = 260, max = 300 } } } },
		recipes = {
			{ id = 99903, profession = 197, name = "Плащ из рунной ткани", nameEn = "Runecloth Cloak", item = 13860,
				search = "плащ из рунной ткани runecloth cloak", crafters = { "danpiel-evergrowing" } },
		},
	},
	orders = {
		{ id = 42, recipe = 99903, name = "Плащ из рунной ткани", profession = 197, crafter = "danpiel-evergrowing",
			crafterName = "Danpiel", forSlug = "тошка-фамилия", forName = "Тошка", note = "к пятнице", status = "open",
			at = 1764870000, updated = 1764870000 },
	},
}
ChronicleLootSync = ChainReactionLootSync -- for the addon before 1.20.0
```

- Strings are Lua literals in double quotes: `\\`, `\"`, `\n`, `\r`, other control bytes as `\ddd`; UTF-8
  passes through unchanged. `items` keys are numbers.
- The file is replaced atomically (temporary file in the same folder, then rename) and only when the
  `sha256:` line differs, so an unchanged answer does not touch it.
- An empty `raids` is still written (`raids = {}`): the addon then shows that there is nothing to reserve.
- `crafts` and `orders` are always written, as `crafts = { professions = {}, crafters = {}, recipes = {} }` and
  `orders = {}` when the site sent none or is older and sent nothing. All keys are plain identifiers (none a Lua
  keyword: the order's "for" is `forSlug`/`forName`). The `sha256:` line covers raids, events, features, uploaded,
  crafts and orders, so a change in orders or recipes rewrites the file.
- `uploaded` also has `orders`, like `signups`: Unix seconds when the site last answered an orders upload from
  this computer, and the sync fetched after it is what the file shows (`uploaded = { …, signups = 0, orders = 0 }`
  is 0 until the first one, or with the `loot` switch off).
- `uploaded` also has `kills`, by the same rule as `raids`, `signups` and `orders` (docs/cr-guild-sync.md,
  "uploaded"): the modification time of the newest SavedVariables file whose kills all got a final answer from
  the site (any of the four statuses), moved only in a pass whose sync answer came after the site took them. So a
  kill the game saved at or before `uploaded.kills` is on the site in that version (or was refused), and the
  raids' `loot` lists of the same file already leave off the bosses it killed. 0 until the first such upload, or
  with the `loot` switch off (`uploaded = { …, orders = 0, kills = 0 }`).
- The last line gives the table its name from before Sidekick 0.39.0, which the addon before 1.20.0 reads. To the addon
  `ChainReactionLootSync` is also the sign that this Sidekick reads `ChainReactionCompanionDB` (below).
- LF line endings, no BOM.

### `WTF/Account/<account>/SavedVariables/ChainReactionCompanion.lua` (the addon writes)

The game names the file after the addon's folder, so the old version writes `ChronicleCompanionForever.lua`. Sidekick
reads, per account, the file of the installed folder (the new name first), else the other name's. While the game is
closed and the renamed addon is installed, Sidekick copies `ChronicleCompanionForever.lua` and `.lua.bak` to
`ChainReactionCompanion.lua` and `.lua.bak` in every account that has no `ChainReactionCompanion.lua` yet, so the
renamed addon starts with the data the old one saved.

The global was `ChronicleCompanionForeverDB` until the addon's 1.20.0. The addon moves the data to
`ChainReactionCompanionDB` as it loads, and saves it under the old name too while the `LootSync.lua` beside it is of a
Sidekick before 0.39.0, which reads only that. A file with a table under both names holds the same data twice, and the
old name is the one in use: it is what an old Sidekick changes.

The addon keeps its award log in `ChainReactionCompanionDB.loot`, outside `collections`:

```lua
ChainReactionCompanionDB = {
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
- Other keys of `loot` (settings, counters) are the addon's own; Sidekick ignores them, except `RaidEdits`,
  `Signups`, `Orders` and `Kills`.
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
- A random's record, which an officer entered by hand, also has `["Guest"] = true` and, when the officer's game
  showed it, `["Class"] = "WARRIOR"` (the game's class file name).
- Sidekick uploads a record when its `Uid` is new or its fingerprint (all its fields) differs from the version
  the site last answered for, from every account's file; records without `Uid`, `Raid` or `Name` are skipped. It
  sends `uid`, `raid`, `name`, `status`, `spec`, `reserves`, `at` and `by`, and for a random's record `guest` and
  `class` too (`Guest` counts only as a Lua `true`).
- The addon drops a record once `uploaded.signups` in `LootSync.lua` is at least its `Changed`, as with the raid
  edits.

The craft orders taken in game are next to them, on an officer's computer: its own, and those its addon took
from members. One record per order made or per answer given:

```lua
		["Orders"] = {
			{ ["Uid"] = "o:Тошка:1764870000", ["Kind"] = "new", ["Name"] = "Тошка", ["Recipe"] = 99903,
			  ["Crafter"] = "danpiel-evergrowing", ["Note"] = "к пятнице", ["At"] = 1764870000,
			  ["Changed"] = 1764870005, ["By"] = "Данпиэль" },
			{ ["Uid"] = "m:42:Danpiel", ["Kind"] = "move", ["Name"] = "Danpiel", ["Order"] = 42,
			  ["Status"] = "accepted", ["At"] = 1764870100, ["Changed"] = 1764870101, ["By"] = "Данпиэль" },
		},
```

- `Kind` `new`: `Name` is the asking character's first name (the sender), `Recipe` the site's recipe id, `Crafter`
  the crafter's slug, `Note` at most 100 characters (may be `""`). `Uid` is `o:<Name>:<At>`.
- `Kind` `move`: `Order` is the site's order id, `Status` `accepted`, `done` or `declined` (sent by the crafter
  character) or `cancelled` (sent by the asking character), `Name` the sender. `Uid` is `m:<Order>:<Name>`; a
  later answer to the same order by the same character replaces the record (the same `Uid`, new fields, a new
  `Changed`).
- `At` is when the player did it, `Changed` when the officer's addon stored it, `By` the officer.
- Sidekick uploads a record when its `Uid` is new or its fingerprint (all its fields) differs from the version
  the site last answered for, from every account's file; records without `Uid` or `Kind` are skipped. It sends
  `uid`, `kind`, `name`, `at`, `by` and the fields of the record's kind.
- The addon drops a record once `uploaded.orders` in `LootSync.lua` is at least its `Changed`, or 7 days after
  `Changed`.

The boss kills an officer's addon saw in guild raids are next to them, one record per boss and site raid:

```lua
		["Kills"] = {
			{
				["Uid"] = "k:42:664",
				["Raid"] = 42,
				["Instance"] = 409,
				["Zone"] = "Огненные Недра",
				["Encounter"] = 664,
				["Name"] = "Магмадар",
				["At"] = 1764870900,
				["By"] = "Данпиэль",
				["Index"] = 2,
				["Count"] = 10,
				["Resets"] = 1765335600,
				["Lockout"] = "1236",
			}, -- [1]
		},
```

- `Uid` is `k:<Raid>:<Encounter>`. `Raid` is the site raid the addon matched the instance to, `Instance` the
  game's instance id and `Zone` its name as the client shows it, `Encounter` the game's encounter id and `Name` the
  boss's name as the client shows it, `At` when the boss died, `By` the officer.
- `Index` (the boss's place in the lockout), `Count` (the bosses the lockout has), `Resets` (when the lockout
  resets, Unix seconds) and `Lockout` (its number, told only by the character that saw the kill) are nil until the
  client's raid info refreshes after the kill; the addon then fills them in on the same record (the same `Uid`).
- Sidekick uploads a record when its `Uid` is new or its fingerprint (all its fields) differs from the version
  the site last answered for, from every account's file, so a record whose details were filled in goes up again;
  records without `Uid` or `Raid` are skipped. A record has no time of change, so of the same `Uid` in several
  files Sidekick takes the one with the most of `Index`, `Count`, `Resets` and `Lockout` filled in (of equal ones, the same
  one every time): a stale copy of an account folder, or an account that left the raid before its raid info
  refreshed, cannot undo the details another file has. It sends every field, `index`, `count`, `resets` and `lockout` only
  when known.
- A kill whose version the game saved at or before `uploaded.kills` in `LootSync.lua` is on the site in that
  version.
