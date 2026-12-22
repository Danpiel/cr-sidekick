package crloot

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

// withoutAlias checks and cuts the last line of a LootSync.lua, which is no data: it names the table a second time.
func withoutAlias(t *testing.T, file []byte) []byte {
	t.Helper()
	data, ok := bytes.CutSuffix(file, []byte("}\nChronicleLootSync = ChainReactionLootSync -- for the addon before 1.20.0\n"))
	require.True(t, ok, "the alias is the last line")
	return append(data[:len(data):len(data)], "}\n"...)
}

func TestTheAddonsDataIsReadUnderBothNames(t *testing.T) {
	t.Parallel()
	db := func(name, uid string) string {
		return name + ` = { ["loot"] = { ["Awards"] = { { ["Uid"] = "` + uid + `" } } } }` + "\n"
	}
	for name, c := range map[string]struct{ file, want string }{
		"before 1.20.0":                  {db("ChronicleCompanionForeverDB", "a"), "a"},
		"since 1.20.0":                   {db("ChainReactionCompanionDB", "a") + "ChronicleCompanionForeverDB = nil\n", "a"},
		"both: the old one is in use":    {db("ChainReactionCompanionDB", "new") + db("ChronicleCompanionForeverDB", "old"), "old"},
		"with the game data, as WoW has": {db("ChainReactionCompanionDB", "a") + "ChainReactionCompanionGameData = {}\n", "a"},
	} {
		awards, err := AwardsFromSavedVariables([]byte(c.file))
		require.NoError(t, err, name)
		require.Len(t, awards, 1, name)
		require.Equal(t, c.want, awards[0].UID, name)
	}
	_, err := AwardsFromSavedVariables([]byte("ChainReactionCompanionDB = nil\nChronicleCompanionForeverDB = nil\n"))
	require.ErrorIs(t, err, errNoDB)
}
