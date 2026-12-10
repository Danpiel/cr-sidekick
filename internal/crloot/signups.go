package crloot

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// MaxSignupsPerRequest is the most signups one POST /api/loot/signups takes.
const MaxSignupsPerRequest = 50

// signupKeyPrefix keys the signups taken in game in the ledger, apart from the
// awards' uids and the raid edits.
const signupKeyPrefix = "signup:"

// GameSignup is a raid signup taken in game (ChronicleCompanionForeverDB.loot.Signups),
// as POST /api/loot/signups takes it: a member's own, handed over to an
// officer's addon, or the officer's.
type GameSignup struct {
	UID    string `json:"uid"`
	Raid   int64  `json:"raid"`
	Name   string `json:"name"`
	Status string `json:"status"`
	// Spec is "" when the member left the spec as it was, which the site then
	// keeps.
	Spec string `json:"spec,omitempty"`
	// Reserves is nil when the member left the reserves as they were, and an
	// empty, non-nil list when they took them all back: the site leaves the
	// reserves alone without the field and drops them all with [], so the two
	// must not be confused (omitzero leaves out only nil).
	Reserves []int64 `json:"reserves,omitzero"`
	// At is when the member made the signup (their addon's time).
	At int64  `json:"at"`
	By string `json:"by"`
	// Changed is when the officer's addon last updated the record; it is part
	// of the fingerprint but not of the upload.
	Changed int64 `json:"-"`
	// Guest marks a signup an officer entered by hand for a character from
	// outside the guild (a random of the raid who told them the item); Class
	// is its class as the game names it ("WARRIOR"), "" when not known.
	Guest bool   `json:"guest,omitempty"`
	Class string `json:"class,omitempty"`
}

// Fingerprint identifies this version of the signup: every field the addon
// saves. An absent Reserves fingerprints apart from an empty one. A guest's
// fingerprint has Guest and Class too.
func (s GameSignup) Fingerprint() string {
	if s.Guest { // a member's signup keeps the fingerprint it had before guests
		return fingerprint(s.UID, s.Raid, s.Name, s.Status, s.Spec, s.Reserves, s.At, s.Changed, s.By, s.Guest, s.Class)
	}
	return fingerprint(s.UID, s.Raid, s.Name, s.Status, s.Spec, s.Reserves, s.At, s.Changed, s.By)
}

// SignupsFromSavedVariables decodes ChronicleCompanionForeverDB.loot.Signups.
// Records without a Uid, a raid or a name are skipped.
func SignupsFromSavedVariables(src []byte) ([]GameSignup, error) {
	d, err := decodeSaved(src)
	return d.signups, err
}

func signupsFromDB(db *Table) []GameSignup {
	loot, _ := db.Get("loot").(*Table)
	var out []GameSignup
	for _, t := range tableList(loot.Get("Signups")) {
		s := GameSignup{
			UID:     luaText(t.Get("Uid")),
			Raid:    luaInt(t.Get("Raid")),
			Name:    luaText(t.Get("Name")),
			Status:  luaText(t.Get("Status")),
			Spec:    luaText(t.Get("Spec")),
			At:      luaInt(t.Get("At")),
			Changed: luaInt(t.Get("Changed")),
			By:      luaText(t.Get("By")),
			Guest:   t.Get("Guest") == true,
			Class:   luaText(t.Get("Class")),
		}
		// The decoder gives an empty table ({}) as an empty *Table and an
		// absent key as nil, so "take all reserves back" and "leave them
		// alone" stay apart. Anything but a table counts as absent: it is
		// safer to leave the reserves alone than to drop them.
		if r, ok := t.Get("Reserves").(*Table); ok {
			s.Reserves = []int64{}
			for _, v := range r.Values() {
				if id := luaInt(v); id > 0 {
					s.Reserves = append(s.Reserves, id)
				}
			}
		}
		if s.UID == "" || s.Raid <= 0 || s.Name == "" {
			continue
		}
		out = append(out, s)
	}
	return out
}

// mergeSignups keeps one version per Uid: the most recently changed, so a
// stale copy of an account folder cannot undo a newer signup.
func mergeSignups(files map[string]*savedFile) map[string]GameSignup {
	out := map[string]GameSignup{}
	for _, f := range files {
		for _, s := range f.signups {
			old, ok := out[s.UID]
			if !ok || s.Changed > old.Changed || s.Changed == old.Changed && s.Fingerprint() > old.Fingerprint() {
				out[s.UID] = s
			}
		}
	}
	return out
}

// signupsAnswered reports whether a file holds signups and the site has a
// final answer for every one (the version the scan merged for its uid).
func signupsAnswered(signups []GameSignup, scan savedScan, sent map[string]string) bool {
	for _, s := range signups {
		if sent[signupKeyPrefix+s.UID] != scan.signups[s.UID].Fingerprint() {
			return false
		}
	}
	return len(signups) > 0
}

// signupResult is the site's answer for one signup: besides the common
// fields, the character it found and the reserves it holds afterwards. Error
// may come with "updated" or "unchanged" too, saying what of the reserves was
// skipped.
type signupResult struct {
	Result
	Slug     string  `json:"slug"`
	Reserves []int64 `json:"reserves"`
}

func (c *api) postSignups(ctx context.Context, signups []GameSignup) ([]signupResult, error) {
	if len(signups) > MaxSignupsPerRequest {
		return nil, fmt.Errorf("cr loot: %d signups in one request", len(signups))
	}
	var out struct {
		Results []signupResult `json:"results"`
	}
	err := c.postJSON(ctx, "/api/loot/signups", struct {
		Signups []GameSignup `json:"signups"`
	}{signups}, &out)
	return out.Results, err
}

// syncSignups uploads the signups taken in game whose uid is new or whose
// fingerprint differs from the version the site last answered for. changed
// reports that the site took a signup that changed a raid, so its sync answer
// is out of date.
func (s *Service) syncSignups(ctx context.Context, c *api, scan savedScan, pr *passResult) (changed bool, err error) {
	signups := scan.signups
	sent := s.loadSent()
	dirty := false
	if scan.complete { // forget uids no file has any more
		for key := range sent {
			uid, ok := strings.CutPrefix(key, signupKeyPrefix)
			if !ok {
				continue
			}
			if _, ok := signups[uid]; !ok {
				delete(sent, key)
				dirty = true
			}
		}
	}
	var pending []GameSignup
	for uid, x := range signups {
		if sent[signupKeyPrefix+uid] != x.Fingerprint() {
			pending = append(pending, x)
		}
	}
	// In the order the members made them, so the site takes them as they came.
	sort.Slice(pending, func(i, j int) bool {
		if pending[i].At != pending[j].At {
			return pending[i].At < pending[j].At
		}
		if pending[i].Changed != pending[j].Changed {
			return pending[i].Changed < pending[j].Changed
		}
		return pending[i].UID < pending[j].UID
	})

	updated, rejected, reason := 0, 0, ""
	for len(pending) > 0 {
		batch := pending[:min(len(pending), MaxSignupsPerRequest)]
		pending = pending[len(batch):]
		var results []signupResult
		if results, err = c.postSignups(ctx, batch); err != nil {
			pr.fail(FeatureLoot, s.reason(err))
			break
		}
		pr.ok(FeatureLoot)
		byUID := make(map[string]signupResult, len(results))
		for i, r := range results {
			if r.UID == "" && i < len(batch) {
				r.UID = batch[i].UID // results are in order
			}
			byUID[r.UID] = r
		}
		for _, x := range batch {
			r, ok := byUID[x.UID]
			// The site answers a signup for good as it does a raid edit.
			if !ok || !raidEditFinal(r.Status) {
				continue // no final answer: send again on the next pass
			}
			sent[signupKeyPrefix+x.UID] = x.Fingerprint()
			dirty = true
			switch r.Status {
			case "rejected":
				rejected++
				if reason == "" {
					reason = r.Error
				}
				s.cfg.Logger.Warn("signup rejected", "uid", x.UID, "raid", x.Raid, "name", x.Name, "status", x.Status,
					"error", r.Error)
				continue
			case "updated":
				updated++
				changed = true
				s.cfg.Logger.Info("signup taken in game uploaded", "raid", x.Raid, "name", x.Name, "slug", r.Slug,
					"status", x.Status, "spec", x.Spec, "reserves", r.Reserves)
			}
			// The signup was taken, but the site may have skipped some of its
			// reserves (closed, not on the list, over the limit): worth a line
			// in the log, not a notification.
			if r.Error != "" {
				s.cfg.Logger.Warn("signup taken without some reserves", "uid", x.UID, "raid", x.Raid, "name", x.Name,
					"sent", x.Reserves, "held", r.Reserves, "error", r.Error)
			}
		}
		s.saveSent()
		dirty = false
	}
	if dirty {
		s.saveSent()
	}
	if updated > 0 {
		pr.moved(FeatureLoot, updated, NoteSignupsUploaded)
	}
	if rejected > 0 {
		s.cfg.Notify(Notice{Kind: NoticeSignupsRejected, Count: rejected, Detail: reason})
	}
	return changed, err
}
