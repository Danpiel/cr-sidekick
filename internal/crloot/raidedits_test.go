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

// writeSavedRaidEdits writes a SavedVariables file with the raid edits and no
// awards, the way WoW serializes it.
func writeSavedRaidEdits(t *testing.T, path string, edits ...RaidEdit) {
	t.Helper()
	var b strings.Builder
	b.WriteString("\nChronicleCompanionForeverDB = {\n[\"loot\"] = {\n[\"Version\"] = 1,\n[\"Awards\"] = {\n},\n[\"RaidEdits\"] = {\n")
	for i, e := range edits {
		fmt.Fprintf(&b, "{\n[\"Uid\"] = %s,\n[\"Raid\"] = %d,\n[\"Changed\"] = %d,\n[\"By\"] = %s,\n", luaString(e.UID), e.Raid, e.At, luaString(e.By))
		if e.Status != "" {
			fmt.Fprintf(&b, "[\"Status\"] = %s,\n", luaString(e.Status))
		}
		if e.Title != "" {
			fmt.Fprintf(&b, "[\"Title\"] = %s,\n", luaString(e.Title))
		}
		if e.Starts != 0 {
			fmt.Fprintf(&b, "[\"Starts\"] = %d,\n", e.Starts)
		}
		if e.SR != 0 {
			fmt.Fprintf(&b, "[\"SR\"] = %d,\n", e.SR)
		}
		fmt.Fprintf(&b, "}, -- [%d]\n", i+1)
	}
	b.WriteString("},\n},\n}\n")
	writeFileLater(t, path, b.String())
}

// A raid changed in game goes up once per version. The site's answer is asked
// again after it took a change, so LootSync.lua shows the change together with
// the upload time that tells the addon the site has it; when that second
// answer fails, the time waits for the next pass.
func TestRaidEdits(t *testing.T) {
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
	// The fake site applies an edit to its raid 42 and changes its ETag.
	h.site.set(func(f *fakeSite) {
		f.raidVerdict = func(e RaidEdit) Result {
			if e.Raid != 42 {
				return Result{UID: e.UID, Status: "rejected", Error: "на сайте нет рейда"}
			}
			r := &f.sync.Raids[0]
			if e.Status != "" {
				r.Status = e.Status
			}
			if e.SR != 0 {
				r.SR = e.SR
			}
			f.etag += "'"
			return Result{UID: e.UID, Status: "updated", Raid: 42}
		}
	})

	open := RaidEdit{UID: "P-1-4", Raid: 42, Status: "open", SR: 3, At: 1764870100, By: "Данпиэль"}
	writeSavedRaidEdits(t, path, open)
	h.svc.Sync(ctx)
	require.Equal(t, [][]RaidEdit{{open}}, h.site.raidPosts)
	require.Equal(t, map[string]any{"edits": []any{map[string]any{
		"uid": "P-1-4", "raid": float64(42), "status": "open", "sr": float64(3), "at": float64(1764870100), "by": "Данпиэль",
	}}}, h.site.raidRaw[0], "unchanged fields are left out")
	require.Equal(t, 2, h.site.count(func(f *fakeSite) int { return f.syncCalls }), "the answer is asked again after the change")
	text := readSync()
	require.Contains(t, text, "starts = 1764870000, status = \"open\", sr = 3,")
	require.Contains(t, text, fmt.Sprintf("calendar = 0, raids = %d, signups = 0, orders = 0, kills = 0 },", modTime()))
	require.Equal(t, FeatureStatus{At: testNow, Count: 1, Note: NoteRaidEditsUploaded}, h.svc.Status().Feature[FeatureLoot])
	require.Equal(t, open.Fingerprint(), h.st.Get().CRLootSent[raidEditKeyPrefix+"P-1-4"])

	// Nothing new: no upload, one conditional GET.
	h.svc.Sync(ctx)
	require.Len(t, h.site.raidPosts, 1)
	require.Equal(t, 3, h.site.count(func(f *fakeSite) int { return f.syncCalls }))

	// A later change of the same raid goes up again, but the second answer
	// fails: the upload time stays until a pass reads the site after it.
	before := modTime()
	locked := open
	locked.Status, locked.At = "locked", open.At+60
	writeSavedRaidEdits(t, path, locked)
	h.site.set(func(f *fakeSite) {
		verdict := f.raidVerdict
		f.raidVerdict = func(e RaidEdit) Result {
			f.syncStatus = http.StatusBadGateway
			return verdict(e)
		}
	})
	h.svc.Sync(ctx)
	require.Len(t, h.site.raidPosts, 2)
	require.Contains(t, readSync(), fmt.Sprintf("raids = %d, signups = 0, orders = 0, kills = 0 },", before), "not yet: the file shows the raid as it was")
	require.Contains(t, readSync(), "status = \"open\"")
	require.Equal(t, before, h.st.Get().CRLootUploaded["raids"])

	h.site.set(func(f *fakeSite) { f.syncStatus = 0 })
	h.svc.Sync(ctx)
	require.Len(t, h.site.raidPosts, 2, "answered: not sent again")
	text = readSync()
	require.Contains(t, text, "status = \"locked\"")
	require.Contains(t, text, fmt.Sprintf("raids = %d, signups = 0, orders = 0, kills = 0 },", modTime()))
	require.Greater(t, modTime(), before)

	// A rejected edit is final for its version and notified; it counts as
	// answered for the upload time.
	gone := RaidEdit{UID: "P-1-5", Raid: 7, Title: "Ony", At: locked.At + 60, By: "Данпиэль"}
	writeSavedRaidEdits(t, path, locked, gone)
	h.svc.Sync(ctx)
	require.Equal(t, []RaidEdit{gone}, h.site.raidPosts[2])
	require.Contains(t, h.notes.all(), Notice{Kind: NoticeRaidEditsRejected, Count: 1, Detail: "на сайте нет рейда"})
	require.Contains(t, readSync(), fmt.Sprintf("raids = %d, signups = 0, orders = 0, kills = 0 },", modTime()))
	h.svc.Sync(ctx)
	require.Len(t, h.site.raidPosts, 3)

	// The addon dropped its answered edits: the ledger forgets them.
	writeSavedRaidEdits(t, path)
	h.svc.Sync(ctx)
	for key := range h.st.Get().CRLootSent {
		require.False(t, strings.HasPrefix(key, raidEditKeyPrefix), key)
	}

	// With loot switched off nothing goes up and raids is 0 in the file.
	h.setFeatures(Features{Roster: true})
	writeSavedRaidEdits(t, path, RaidEdit{UID: "P-1-6", Raid: 42, Status: "done", At: gone.At + 60})
	h.svc.Sync(ctx)
	require.Len(t, h.site.raidPosts, 3)
	require.Contains(t, readSync(), "calendar = 0, raids = 0, signups = 0, orders = 0, kills = 0 },")
}
