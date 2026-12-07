package crloot

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// MaxRaidEditsPerRequest is the most raid edits one POST /api/loot/raids takes.
const MaxRaidEditsPerRequest = 50

// raidEditKeyPrefix keys the raid edits in the ledger, apart from the awards' uids.
const raidEditKeyPrefix = "raidedit:"

// RaidEdit is a change an officer made to a site raid in game
// (ChronicleCompanionForeverDB.loot.RaidEdits), as POST /api/loot/raids takes
// it. Status, Title, Starts and SR are empty or 0 when unchanged.
type RaidEdit struct {
	UID    string `json:"uid"`
	Raid   int64  `json:"raid"`
	Status string `json:"status,omitempty"`
	Title  string `json:"title,omitempty"`
	Starts int64  `json:"starts,omitempty"`
	SR     int64  `json:"sr,omitempty"`
	// At is when the addon last changed the record (its Changed).
	At int64  `json:"at"`
	By string `json:"by"`
}

// Fingerprint identifies this version of the edit: every field the addon saves.
func (e RaidEdit) Fingerprint() string {
	return fingerprint(e.UID, e.Raid, e.Status, e.Title, e.Starts, e.SR, e.At, e.By)
}

// RaidEditsFromSavedVariables decodes ChronicleCompanionForeverDB.loot.RaidEdits.
// Records without a Uid or a raid are skipped.
func RaidEditsFromSavedVariables(src []byte) ([]RaidEdit, error) {
	d, err := decodeSaved(src)
	return d.raidEdits, err
}

func raidEditsFromDB(db *Table) []RaidEdit {
	loot, _ := db.Get("loot").(*Table)
	var out []RaidEdit
	for _, t := range tableList(loot.Get("RaidEdits")) {
		e := RaidEdit{
			UID:    luaText(t.Get("Uid")),
			Raid:   luaInt(t.Get("Raid")),
			Status: luaText(t.Get("Status")),
			Title:  luaText(t.Get("Title")),
			Starts: luaInt(t.Get("Starts")),
			SR:     luaInt(t.Get("SR")),
			At:     luaInt(t.Get("Changed")),
			By:     luaText(t.Get("By")),
		}
		if e.UID == "" || e.Raid <= 0 {
			continue
		}
		out = append(out, e)
	}
	return out
}

// mergeRaidEdits keeps one version per Uid: the most recently changed, so a
// stale copy of an account folder cannot undo a newer change.
func mergeRaidEdits(files map[string]*savedFile) map[string]RaidEdit {
	out := map[string]RaidEdit{}
	for _, f := range files {
		for _, e := range f.raidEdits {
			old, ok := out[e.UID]
			if !ok || e.At > old.At || e.At == old.At && e.Fingerprint() > old.Fingerprint() {
				out[e.UID] = e
			}
		}
	}
	return out
}

// raidEditsAnswered reports whether a file holds raid edits and the site has a
// final answer for every one (the version the scan merged for its uid).
func raidEditsAnswered(edits []RaidEdit, scan savedScan, sent map[string]string) bool {
	for _, e := range edits {
		if sent[raidEditKeyPrefix+e.UID] != scan.raidEdits[e.UID].Fingerprint() {
			return false
		}
	}
	return len(edits) > 0
}

func (c *api) postRaidEdits(ctx context.Context, edits []RaidEdit) ([]Result, error) {
	if len(edits) > MaxRaidEditsPerRequest {
		return nil, fmt.Errorf("cr loot: %d raid edits in one request", len(edits))
	}
	var out struct {
		Results []Result `json:"results"`
	}
	err := c.postJSON(ctx, "/api/loot/raids", struct {
		Edits []RaidEdit `json:"edits"`
	}{edits}, &out)
	return out.Results, err
}

// raidEditFinal reports whether the site answered a raid edit for good.
func raidEditFinal(status string) bool {
	switch status {
	case "updated", "unchanged", "rejected":
		return true
	}
	return false
}

// syncRaidEdits uploads the raid edits whose uid is new or whose fingerprint
// differs from the version the site last answered for. changed reports that the
// site took an edit that changed a raid, so its sync answer is out of date.
func (s *Service) syncRaidEdits(ctx context.Context, c *api, scan savedScan, pr *passResult) (changed bool, err error) {
	edits := scan.raidEdits
	sent := s.loadSent()
	dirty := false
	if scan.complete { // forget uids no file has any more
		for key := range sent {
			uid, ok := strings.CutPrefix(key, raidEditKeyPrefix)
			if !ok {
				continue
			}
			if _, ok := edits[uid]; !ok {
				delete(sent, key)
				dirty = true
			}
		}
	}
	var pending []RaidEdit
	for uid, e := range edits {
		if sent[raidEditKeyPrefix+uid] != e.Fingerprint() {
			pending = append(pending, e)
		}
	}
	sort.Slice(pending, func(i, j int) bool {
		if pending[i].At != pending[j].At {
			return pending[i].At < pending[j].At
		}
		return pending[i].UID < pending[j].UID
	})

	updated, rejected, reason := 0, 0, ""
	for len(pending) > 0 {
		batch := pending[:min(len(pending), MaxRaidEditsPerRequest)]
		pending = pending[len(batch):]
		var results []Result
		if results, err = c.postRaidEdits(ctx, batch); err != nil {
			pr.fail(FeatureLoot, s.reason(err))
			break
		}
		pr.ok(FeatureLoot)
		byUID := make(map[string]Result, len(results))
		for i, r := range results {
			if r.UID == "" && i < len(batch) {
				r.UID = batch[i].UID // results are in order
			}
			byUID[r.UID] = r
		}
		for _, e := range batch {
			r, ok := byUID[e.UID]
			if !ok || !raidEditFinal(r.Status) {
				continue // no final answer: send again on the next pass
			}
			sent[raidEditKeyPrefix+e.UID] = e.Fingerprint()
			dirty = true
			switch r.Status {
			case "rejected":
				rejected++
				if reason == "" {
					reason = r.Error
				}
				s.cfg.Logger.Warn("raid edit rejected", "uid", e.UID, "raid", e.Raid, "error", r.Error)
			case "updated":
				updated++
				changed = true
				s.cfg.Logger.Info("raid changed in game uploaded", "raid", e.Raid, "status", e.Status, "title", e.Title,
					"starts", e.Starts, "sr", e.SR)
			}
		}
		s.saveSent()
		dirty = false
	}
	if dirty {
		s.saveSent()
	}
	if updated > 0 {
		pr.moved(FeatureLoot, updated, NoteRaidEditsUploaded)
	}
	if rejected > 0 {
		s.cfg.Notify(Notice{Kind: NoticeRaidEditsRejected, Count: rejected, Detail: reason})
	}
	return changed, err
}
