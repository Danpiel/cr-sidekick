# Chain Reaction guild sync

Sidekick is the bridge between the guild site [cr.danpiel.net](https://cr.danpiel.net) and the WoW Forever addon
Chain Reaction Companion (`/cr`; folder `ChainReactionCompanion`, `ChronicleCompanionForever` before the rename; SavedVariables global `ChainReactionCompanionDB`, `ChronicleCompanionForeverDB` before 1.20.0). The addon cannot do HTTP, so Sidekick carries data both ways through files:

```
site ──GET /api/loot/sync──▶ Sidekick ──LootSync.lua──▶ addon (raids, upcoming events, features)
site ◀──POST /api/…─────── Sidekick ◀──SavedVariables── addon (loot awards, roster changes, bank, calendar)
```

This extends [cr-loot-sync.md](cr-loot-sync.md): the same officer sign-in (Bearer token from the device flow),
the same `LootSync.lua` and the same SavedVariables file. Everything here is additive; `version` stays 1.

Six features can be switched on and off in Sidekick's settings window (all on by default). Sidekick writes the
switches into `LootSync.lua` so the addon can skip capturing what is switched off, and never uploads a switched-off
feature:

| Feature    | Direction   | What                                                                    |
|------------|-------------|-------------------------------------------------------------------------|
| `loot`     | both        | reserves to the game, awards to the site (cr-loot-sync.md)              |
| `roster`   | game → site | joins, leaves, kicks, invites, promotions, demotions (game's guild log) |
| `bank`     | game → site | guild bank tabs' contents, money and transaction log                    |
| `calendar` | game → site | the in-game guild calendar (guild events and announcements)             |
| `events`   | site → game | upcoming site events, which an officer can add to the in-game calendar  |
| `gamedata` | game → site | what the addon sees of the game, for the LibForever* libraries (cr-gamedata.md) |

Only data of the site's own guild is accepted: every upload carries the guild name as the game shows it, and the
site rejects a request whose `guild` is not its guild (`{"error":"wrong_guild"}`, HTTP 422).

## Site → game: `GET /api/loot/sync`

The answer gains `events`, the guild's upcoming events from now to 14 days ahead, soonest first:

```json
"events": [
  {"id": "raid-12", "title": "Огненные Недра", "starts": 1796420700, "kind": "raid", "zoneName": "Огненные Недра",
   "signups": 18, "url": "https://cr.danpiel.net/loot/12", "calendar": false}
]
```

- `id` is stable (`raid-<raid id>` for the site's loot raids; other kinds may come later with their own prefix).
- `kind`: `raid` (the only one so far).
- `signups`: characters signed up as coming (status yes).
- `calendar`: whether the in-game calendar the site last received (see below) has an event on the same day
  starting within 2 hours of `starts`; the addon uses it to offer "add to calendar" only where it is missing.

## Game → site

All three endpoints take the officer token, answer 401/403 like the loot API, take at most 200 entries per
request, and are idempotent: sending the same body again changes nothing.

### `POST /api/guild/roster`

```json
{"guild": "Chain Reaction", "events": [
  {"uid": "Player-1234-0ABC-1796413531-7", "kind": "kick", "name": "Тошка", "actor": "Данпиэль",
   "rank": "", "at": 1796413531}
]}
```

- `kind`: `join`, `leave`, `kick`, `invite`, `promote`, `demote`.
  - `kick`: `name` was removed by `actor`.
  - `invite`: `actor` invited `name`; the invitee has not joined yet.
  - `promote` and `demote`: `actor` changed `name`'s rank to `rank` (the rank's name).
  - `join` and `leave` have no actor.
- `name` and `actor` are character names as the game prints them, no realm: on WoW Forever a first name and a
  surname ("Sarkicist Ion"). The site matches them to its roster by name and surname, else by a unique first name.
- Since addon 1.6.0 the events come from the game's guild event log, which gives an entry's age only in whole hours
  (old ones in days and months), so `at` is approximate. Their `uid` is `r1-` and a hash of the kind, name, actor,
  rank and the hour: two clients reading the same entry in the same hour send the same uid. A client without the
  log reads the game chat, with a uid unique per recording client (`<player GUID>-<time>-<counter>`).
- Several officers may see the same change: the site treats events of the same `kind` and `name` (and `rank` for
  `promote` and `demote`) within 2 hours as one and keeps the first.
- The site matches a game `join`, `leave` or `kick` with the roster change its Armory worker notices: it adds the
  actor and the exact time to that change instead of showing it twice.

Answer: `{"results": [{"uid": "…", "status": "added|merged|exists|rejected", "error": "…"}]}`, in request order.
`merged` means the event joined one the site already had (from another officer or from the Armory worker).

### `POST /api/guild/bank`

```json
{"guild": "Chain Reaction", "at": 1796413531, "money": 12345678,
 "tabs": [{"index": 1, "name": "Расходка", "icon": 133784,
           "items": [{"slot": 1, "item": 13444, "count": 20, "name": "Major Mana Potion"}]}],
 "log": [{"uid": "b1-5f3a…", "tab": 1, "kind": "withdraw", "name": "Тошка", "item": 13444,
          "itemName": "Major Mana Potion", "count": 5, "money": 0, "toTab": 0, "at": 1796410000}]}
```

- `money` is in copper, `-1` when the client did not see it.
- `tabs` lists only the tabs the officer could view. Each one replaces the site's copy of that tab when `at` is
  newer than the copy's; other tabs stay. An empty `items` list means an empty tab.
- `log` kinds: `deposit`, `withdraw`, `move` (from `tab` to `toTab`), `repair`, `depositMoney`, `withdrawMoney`,
  `buyTab`. Money entries have `item` 0 and the amount in `money`.
- The game gives a log entry's age only in whole hours, so `at` is approximate. `uid` is built by the addon from
  the entry's fields and its hour (see the addon section). The site also treats entries with the same tab, kind,
  name, item, count and money within 2 hours as one.

Answer: `{"tabs": "updated|stale", "results": [{"uid": "…", "status": "added|exists|rejected", "error": "…"}]}`.

### `POST /api/guild/calendar`

```json
{"guild": "Chain Reaction", "at": 1796413531, "from": 1796342400, "to": 1798934400,
 "events": [{"uid": "cal-1796420700-ОН", "title": "ОН рейд", "calendarType": "GUILD_EVENT", "type": "raid",
             "starts": 1796420700, "creator": "Данпиэль", "description": "Сбор у входа"}]}
```

- A snapshot: the site replaces the in-game events it has with `starts` between `from` and `to` by these, when
  `at` is newer than its last calendar snapshot.
- `calendarType`: `GUILD_EVENT` or `GUILD_ANNOUNCEMENT` (the addon sends no personal, holiday or lockout entries).
- `type`: `raid`, `dungeon`, `pvp`, `meeting`, `other`.

Answer: `{"status": "updated|stale", "events": 3}`.

## `LootSync.lua` additions

```lua
ChainReactionLootSync = {
	version = 1, site = "…", guild = "…", generated = 1796413531,
	features = { loot = true, roster = true, bank = true, calendar = true, events = true, gamedata = true },
	uploaded = { awards = 1796413531, roster = 1796413531, bank = 1796410020, calendar = 0, raids = 0, signups = 0, orders = 0, kills = 0 },
	raids = { … },
	events = {
		{ id = "raid-12", title = "Огненные Недра", starts = 1796420700, kind = "raid", zoneName = "Огненные Недра",
		  signups = 18, url = "https://cr.danpiel.net/loot/12", calendar = false },
	},
}
```

With `events` switched off, `events = {}`. The `-- sha256:` line covers raids, events, features and uploaded (and the craft orders' crafts and orders, docs/cr-loot-sync.md), so a
change of any of them rewrites the file.

`uploaded` tells the addon what is on the site, for its sync status. For each part (`awards`, `roster`, `bank`,
`calendar`) it is the time the game saved the SavedVariables file (the file's modification time, Unix seconds) of
the last upload of that part that Sidekick finished: every entry of the part it read from that file got a 200
answer from the site (added, merged, exists or rejected alike). So whatever the addon recorded at or before that
time is on the site (or was refused), and an entry recorded later is still waiting for a `/reload` and Sidekick.
`0`: nothing uploaded yet, or the feature is switched off. With several accounts it is the newest such file of
all. After an upload Sidekick rewrites `LootSync.lua` with the new times and its last sync answer, so the next
`/reload` shows them.

`raids` is the same for the raid edits (`loot.RaidEdits`, docs/cr-loot-sync.md), with one more condition: it
moves only in a pass whose sync answer came after the site took the edits, so the `raids` of the same file
already show them. The addon drops an edit it keeps as pending once `uploaded.raids` is at least the edit's
`Changed`. It is 0 while loot is switched off.

`signups` is the same for the signups taken in game (`loot.Signups`, docs/cr-loot-sync.md): it moves only in a
pass whose sync answer came after the site took them, so the raids' `signups`, `declined` and `reserves` of the
same file already show them. The addon drops a signup it keeps once `uploaded.signups` is at least its
`Changed`. It is 0 while loot is switched off.

`orders` and `kills` are the same for the craft orders (`loot.Orders`) and the boss kills (`loot.Kills`) taken in
game, docs/cr-loot-sync.md: each moves only in a pass whose sync answer came after the site took them, so the
`orders`, and the raids' `loot` lists without the bosses already killed in the lockout, of the same file already
show them. Both are 0 while loot is switched off.

## SavedVariables additions

The addon keeps guild data in `ChainReactionCompanionDB.guild`, next to `loot` and apart from `collections`:

```lua
ChainReactionCompanionDB.guild = {
	Version = 1,
	Counter = 12,
	Roster = {   -- roster changes, kept 60 days
		{ Uid = "r1-…", Kind = "promote", Name = "Ты Жив", Actor = "Sarkicist Ion", Rank = "Рейдер",
		  Guild = "Chain Reaction", At = 1796413200, Seen = 1796416800 }, -- from the guild log; Seen: the addon's own
		{ Uid = "Player-1234-0ABC-1796413531-7", Kind = "kick", Name = "Тошка", Actor = "Данпиэль", Rank = "",
		  Guild = "Chain Reaction", At = 1796413531 },                    -- from the chat (a client without the log)
	},
	Bank = {     -- the last look at the bank
		At = 1796413531, Guild = "Chain Reaction", Money = 12345678,
		Tabs = { { Index = 1, Name = "Расходка", Icon = 133784,
		           Items = { { Slot = 1, Item = 13444, Count = 20, Name = "Major Mana Potion" } } } },
	},
	BankLog = {  -- transaction log entries, kept 60 days
		{ Uid = "b1-…", Tab = 1, Kind = "withdraw", Name = "Тошка", Item = 13444, ItemName = "Major Mana Potion",
		  Count = 5, Money = 0, ToTab = 0, At = 1796410000 },
	},
	Calendar = { -- the last read of the guild calendar
		At = 1796413531, Guild = "Chain Reaction", From = 1796342400, To = 1798934400,
		Events = { { Uid = "cal-1796420700-ОН", Title = "ОН рейд", CalendarType = "GUILD_EVENT", Type = "raid",
		             Starts = 1796420700, Creator = "Данпиэль", Description = "Сбор у входа" } },
	},
}
```

- Field names are as above; Sidekick maps them to the JSON names of the endpoints (lower camel case).
- `Bank.Tabs` holds only tabs the player could view. `Bank.Money` is -1 when unknown.
- `Bank`, `Calendar` and `Roster` are what the player saw; another officer's addon may have seen more.

## Sidekick

- Reads `guild` from every account's SavedVariables, like `loot.Awards`, when the file changes.
- Roster events and bank log entries are uploaded once per uid, and again only when their fields change.
- The bank and the calendar are uploaded when their `At` is newer than the one uploaded last.
- It remembers what it sent in the same ledger as the loot awards, keyed apart.
- The settings window shows, per feature, what went out and came in last and when.
