package crloot

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// MaxKillsPerRequest is the most boss kills one POST /api/loot/kills takes.
const MaxKillsPerRequest = 50

// killKeyPrefix keys the boss kills seen in game in the ledger, apart from the
// awards' uids, the raid edits, the signups and the craft order records.
const killKeyPrefix = "kill:"

// BossKill is a raid boss kill an officer's addon saw in a guild raid
// (ChainReactionCompanionDB.loot.Kills), as POST /api/loot/kills takes it.
// The site learns from the kills which bosses of the weekly lockout are dead
// already, so the later raids of the same lockout leave their loot off the soft
// reserves.
type BossKill struct {
	// UID is "k:<raid>:<encounter>": one record per boss and site raid.
	UID  string `json:"uid"`
	Raid int64  `json:"raid"`
	// Instance is the game's map id of the instance, Zone its name as the
	// client shows it.
	Instance int64  `json:"instance"`
	Zone     string `json:"zone"`
	// Encounter is the game's encounter id, Name the boss as the client names
	// it.
	Encounter int64  `json:"encounter"`
	Name      string `json:"name"`
	// At is when the boss died, By the officer whose addon saw it.
	At int64  `json:"at"`
	By string `json:"by"`
	// Index, Count and Resets come from the client's raid info, which refreshes
	// only some time after the kill: the boss's place in the lockout, how many
	// bosses it has, and when it resets (Unix seconds). The addon fills them in
	// later, so they are 0 (and left out of the upload) until then.
	Index  int64 `json:"index,omitempty"`
	Count  int64 `json:"count,omitempty"`
	Resets int64 `json:"resets,omitempty"`
	// Group is who was there when the boss died, "Name Surname:CLASS;…", since
	// addon 1.22.0; "" for none.
	Group string `json:"group,omitempty"`
	// Lockout is the number of the lockout the kill is in, since addon 2.1.2;
	// filled in later, as Resets, by the character that saw the kill.
	Lockout string `json:"lockout,omitempty"`
}

// Fingerprint identifies this version of the kill: every field the addon
// saves, so filling in Index, Count or Resets makes a new version that goes up
// again. A kill without a Group or a Lockout keeps the fingerprint it had before
// there was one, so an update of Sidekick sends no old kill again.
func (k BossKill) Fingerprint() string {
	fields := []any{k.UID, k.Raid, k.Instance, k.Zone, k.Encounter, k.Name, k.At, k.By, k.Index, k.Count, k.Resets}
	if k.Group != "" {
		fields = append(fields, k.Group)
	}
	if k.Lockout != "" {
		fields = append(fields, "lockout", k.Lockout)
	}
	return fingerprint(fields...)
}

// details counts the fields the addon fills in only after the kill (Index,
// Count, Resets, Lockout); the more of them a record has, the further along it
// is.
func (k BossKill) details() int {
	n := 0
	for _, v := range []int64{k.Index, k.Count, k.Resets} {
		if v > 0 {
			n++
		}
	}
	if k.Lockout != "" {
		n++
	}
	return n
}

// KillsFromSavedVariables decodes ChainReactionCompanionDB.loot.Kills.
// Records without a Uid or a raid are skipped.
func KillsFromSavedVariables(src []byte) ([]BossKill, error) {
	d, err := decodeSaved(src)
	return d.kills, err
}

func killsFromDB(db *Table) []BossKill {
	loot, _ := db.Get("loot").(*Table)
	var out []BossKill
	for _, t := range tableList(loot.Get("Kills")) {
		k := BossKill{
			UID:       luaText(t.Get("Uid")),
			Raid:      luaInt(t.Get("Raid")),
			Instance:  luaInt(t.Get("Instance")),
			Zone:      luaText(t.Get("Zone")),
			Encounter: luaInt(t.Get("Encounter")),
			Name:      luaText(t.Get("Name")),
			At:        luaInt(t.Get("At")),
			By:        luaText(t.Get("By")),
			Index:     luaInt(t.Get("Index")),
			Count:     luaInt(t.Get("Count")),
			Resets:    luaInt(t.Get("Resets")),
			Group:     luaText(t.Get("Group")),
			Lockout:   luaText(t.Get("Lockout")),
		}
		if k.UID == "" || k.Raid <= 0 {
			continue
		}
		out = append(out, k)
	}
	return out
}

// mergeKills keeps one version per Uid: the one with the most details filled
// in. A kill record has no time of change, but the addon only ever adds to it,
// so a stale copy of an account folder, or another account that left the raid
// before its raid info refreshed, cannot undo the details another file has. Of
// equally complete versions the larger fingerprint wins, so the choice does not
// depend on the order the files are read in.
func mergeKills(files map[string]*savedFile) map[string]BossKill {
	out := map[string]BossKill{}
	for _, f := range files {
		for _, k := range f.kills {
			old, ok := out[k.UID]
			if !ok || k.details() > old.details() || k.details() == old.details() && k.Fingerprint() > old.Fingerprint() {
				out[k.UID] = k
			}
		}
	}
	return out
}

// killsAnswered reports whether a file holds boss kills and the site has a
// final answer for every one (the version the scan merged for its uid).
func killsAnswered(kills []BossKill, scan savedScan, sent map[string]string) bool {
	for _, k := range kills {
		if sent[killKeyPrefix+k.UID] != scan.kills[k.UID].Fingerprint() {
			return false
		}
	}
	return len(kills) > 0
}

func (c *api) postKills(ctx context.Context, kills []BossKill) ([]Result, error) {
	if len(kills) > MaxKillsPerRequest {
		return nil, fmt.Errorf("cr loot: %d boss kills in one request", len(kills))
	}
	var out struct {
		Results []Result `json:"results"`
	}
	err := c.postJSON(ctx, "/api/loot/kills", struct {
		Kills []BossKill `json:"kills"`
	}{kills}, &out)
	return out.Results, err
}

// killFinal reports whether the site answered a boss kill for good.
func killFinal(status string) bool {
	switch status {
	case "added", "updated", "unchanged", "rejected":
		return true
	}
	return false
}

// syncKills uploads the boss kills whose uid is new or whose fingerprint
// differs from the version the site last answered for. changed reports that the
// site added or updated a kill, which may take bosses off the loot lists of
// later raids of the lockout, so its sync answer is out of date. A site without
// the endpoint is not an error: its kills wait, unanswered, until the site has
// it.
func (s *Service) syncKills(ctx context.Context, c *api, scan savedScan, pr *passResult) (changed bool, err error) {
	kills := scan.kills
	sent := s.loadSent()
	dirty := false
	if scan.complete { // forget uids no file has any more
		for key := range sent {
			uid, ok := strings.CutPrefix(key, killKeyPrefix)
			if !ok {
				continue
			}
			if _, ok := kills[uid]; !ok {
				delete(sent, key)
				dirty = true
			}
		}
	}
	var pending []BossKill
	for uid, k := range kills {
		if sent[killKeyPrefix+uid] != k.Fingerprint() {
			pending = append(pending, k)
		}
	}
	// In the order the bosses died, so the site learns the lockout as it went.
	sort.Slice(pending, func(i, j int) bool {
		if pending[i].At != pending[j].At {
			return pending[i].At < pending[j].At
		}
		return pending[i].UID < pending[j].UID
	})

	taken, rejected, reason := 0, 0, ""
	for len(pending) > 0 {
		batch := pending[:min(len(pending), MaxKillsPerRequest)]
		pending = pending[len(batch):]
		var results []Result
		if results, err = c.postKills(ctx, batch); err != nil {
			if noEndpoint(err) {
				if !s.killsMissing {
					s.killsMissing = true
					s.cfg.Logger.Warn("the site has no boss kills API yet; kills seen in game wait", "err", err)
				}
				err = nil
				break
			}
			pr.fail(FeatureLoot, s.reason(err))
			break
		}
		s.killsMissing = false
		pr.ok(FeatureLoot)
		byUID := make(map[string]Result, len(results))
		for i, r := range results {
			if r.UID == "" && i < len(batch) {
				r.UID = batch[i].UID // results are in order
			}
			byUID[r.UID] = r
		}
		for _, k := range batch {
			r, ok := byUID[k.UID]
			if !ok || !killFinal(r.Status) {
				continue // no final answer: send again on the next pass
			}
			sent[killKeyPrefix+k.UID] = k.Fingerprint()
			dirty = true
			switch r.Status {
			case "rejected":
				rejected++
				if reason == "" {
					reason = r.Error
				}
				s.cfg.Logger.Warn("boss kill rejected", "uid", k.UID, "raid", k.Raid, "boss", k.Name, "error", r.Error)
			case "added", "updated":
				taken++
				changed = true
				s.cfg.Logger.Info("boss kill seen in game uploaded", "uid", k.UID, "raid", k.Raid, "boss", k.Name,
					"status", r.Status, "index", k.Index, "count", k.Count, "resets", k.Resets)
			}
		}
		s.saveSent()
		dirty = false
	}
	if dirty {
		s.saveSent()
	}
	if taken > 0 {
		pr.moved(FeatureLoot, taken, NoteKillsUploaded)
	}
	if rejected > 0 {
		s.cfg.Notify(Notice{Kind: NoticeKillsRejected, Count: rejected, Detail: reason})
	}
	return changed, err
}
