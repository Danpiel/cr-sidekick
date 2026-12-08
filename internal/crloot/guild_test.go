package crloot

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGuildFromRealisticSavedVariables(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("testdata/ChronicleCompanionForever.lua")
	require.NoError(t, err)
	d, err := decodeSaved(src)
	require.NoError(t, err)
	awards, guild := d.awards, d.guild
	require.Len(t, awards, 3, "the loot awards next to the guild data")
	require.Equal(t, []RaidEdit{
		{UID: "Player-5826-0A1B2C3D-1764870000-4", Raid: 42, Status: "locked", SR: 2, At: 1764870100, By: "Данпиэль"},
		{UID: "Player-5826-0A1B2C3D-1764870000-5", Raid: 43, Title: `БВЛ "второй" заход`, Starts: 1764960000, At: 1764870200, By: "Данпиэль"},
	}, d.raidEdits, "the raid edits; the one without a Uid is skipped")
	require.Equal(t, []GameSignup{
		{UID: "42:Тошка", Raid: 42, Name: "Тошка", Status: "yes", Spec: "priest_healer", Reserves: []int64{18814, 17076},
			At: 1764870000, Changed: 1764870050, By: "Данпиэль"},
		{UID: "42:Вася", Raid: 42, Name: "Вася", Status: "no", Reserves: []int64{}, At: 1764870100, Changed: 1764870150, By: "Данпиэль"},
		{UID: "43:Данпиэль", Raid: 43, Name: "Данпиэль", Status: "maybe", At: 1764870200, Changed: 1764870200, By: "Данпиэль"},
	}, d.signups, "the signups taken in game: an empty Reserves stays an empty list, an absent one nil; the one without a Name is skipped")

	require.Equal(t, []RosterEvent{
		{UID: "Player-1234-0ABC-1796413531-7", Kind: "kick", Name: "Тошка", Actor: "Данпиэль", Guild: "Chain Reaction", At: 1796413531},
		{UID: "Player-1234-0ABC-1796413600-8", Kind: "promote", Name: "Кексик", Actor: "Данпиэль", Rank: "Офицер", Guild: "Chain Reaction", At: 1796413600},
	}, guild.Roster)
	require.Equal(t, &BankSnapshot{At: 1796413531, Guild: "Chain Reaction", Money: 12345678, Tabs: []BankTab{
		{Index: 1, Name: "Расходка", Icon: 133784, Items: []BankItem{
			{Slot: 1, Item: 13444, Count: 20, Name: "Major Mana Potion"},
			{Slot: 7, Item: 12360, Count: 1, Name: "Arcanite Bar"},
		}},
		{Index: 2, Name: "Пусто", Icon: 134400, Items: []BankItem{}},
	}}, guild.Bank)
	require.Equal(t, []BankLogEntry{
		{UID: "b1-withdraw-13444-5-Тошка-499003", Tab: 1, Kind: "withdraw", Name: "Тошка", Item: 13444,
			ItemName: "Major Mana Potion", Count: 5, At: 1796410000, Guild: "Chain Reaction"},
		{UID: "b0-depositMoney-0-0-Кексик-499003", Kind: "depositMoney", Name: "Кексик", Money: 500000,
			At: 1796410000, Guild: "Chain Reaction"},
	}, guild.BankLog)
	require.Equal(t, &CalendarSnapshot{At: 1796413531, Guild: "Chain Reaction", From: 1796342400, To: 1798934400,
		Events: []CalendarEvent{{UID: "cal-1796420700-ОН", Title: "ОН рейд", CalendarType: "GUILD_EVENT", Type: "raid",
			Starts: 1796420700, Creator: "Данпиэль", Description: "Сбор у входа\nв 19:45"}}}, guild.Calendar)

	same, err := GuildFromSavedVariables(src)
	require.NoError(t, err)
	require.Equal(t, guild, same)
}

func TestGuildFromSavedVariablesEdges(t *testing.T) {
	t.Parallel()
	guild, err := GuildFromSavedVariables([]byte(`ChronicleCompanionForeverDB = { loot = {} }`))
	require.NoError(t, err)
	require.Equal(t, GuildData{}, guild, "no guild table: nothing")

	_, err = GuildFromSavedVariables([]byte(`Other = {}`))
	require.ErrorIs(t, err, errNoDB)

	guild, err = GuildFromSavedVariables([]byte(`ChronicleCompanionForeverDB = { guild = {
		Roster = { { Kind = "join", Name = "x" }, "junk", { Uid = "r1", Kind = "join", Name = "Y", At = 5 } },
		Bank = { At = 7, Guild = "G", Tabs = { { Index = 1 } } },
		BankLog = { { Uid = "l1", Kind = "deposit", At = 3 }, { Kind = "deposit" } },
		Calendar = { At = 9, Guild = "G" },
	} }`))
	require.NoError(t, err)
	require.Equal(t, []RosterEvent{{UID: "r1", Kind: "join", Name: "Y", At: 5}}, guild.Roster, "entries without a Uid are skipped")
	require.Equal(t, &BankSnapshot{At: 7, Guild: "G", Money: -1, Tabs: []BankTab{{Index: 1, Items: []BankItem{}}}}, guild.Bank,
		"money unknown without Money")
	require.Equal(t, []BankLogEntry{{UID: "l1", Kind: "deposit", At: 3, Guild: "G"}}, guild.BankLog, "log entries take the bank's guild")
	require.Equal(t, &CalendarSnapshot{At: 9, Guild: "G", Events: []CalendarEvent{}}, guild.Calendar)
}

func TestMergeSavedNewestWins(t *testing.T) {
	t.Parallel()
	old := &savedFile{guild: GuildData{
		Roster:   []RosterEvent{{UID: "r", Kind: "join", Name: "A", At: 1, Guild: "G"}},
		Bank:     &BankSnapshot{At: 10, Guild: "G", Money: 1},
		BankLog:  []BankLogEntry{{UID: "l", Count: 1, At: 1, Guild: "G"}},
		Calendar: &CalendarSnapshot{At: 10, Guild: "G"},
	}}
	newer := &savedFile{guild: GuildData{
		Roster:   []RosterEvent{{UID: "r", Kind: "join", Name: "A", At: 2, Guild: "G"}},
		Bank:     &BankSnapshot{At: 20, Guild: "G", Money: 2},
		BankLog:  []BankLogEntry{{UID: "l", Count: 2, At: 2, Guild: "G"}},
		Calendar: &CalendarSnapshot{At: 20, Guild: "G"},
	}}
	other := &savedFile{guild: GuildData{
		Bank:     &BankSnapshot{At: 30, Guild: "Other", Money: 3},
		Calendar: &CalendarSnapshot{At: 5, Guild: "Other"},
	}}
	for _, files := range []map[string]*savedFile{
		{"a": old, "b": newer, "c": other},
		{"a": newer, "b": old, "c": other},
	} {
		scan := mergeSaved(files)
		require.Equal(t, int64(2), scan.roster["r"].At)
		require.Equal(t, int64(2), scan.bankLog["l"].Count)
		require.Equal(t, int64(2), scan.banks["G"].Money, "per guild: another guild's newer bank does not replace it")
		require.Equal(t, int64(3), scan.banks["Other"].Money)
		require.Equal(t, int64(20), scan.calendars["G"].At)
		require.Equal(t, int64(5), scan.calendars["Other"].At)
	}
}
