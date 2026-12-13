package crloot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// MaxOrdersPerRequest is the most records one POST /api/loot/orders takes.
const MaxOrdersPerRequest = 50

// orderKeyPrefix keys the craft order records taken in game in the ledger,
// apart from the awards' uids, the raid edits and the signups.
const orderKeyPrefix = "order:"

// Kinds of GameOrder.
const (
	OrderNew  = "new"
	OrderMove = "move"
)

// GameOrder is a craft order record taken in game
// (ChronicleCompanionForeverDB.loot.Orders), as POST /api/loot/orders takes
// it: a new order (Kind "new": Name asks Crafter for Recipe) or an answer to
// one (Kind "move": Name, the sender, sets Order to Status).
type GameOrder struct {
	UID  string `json:"uid"`
	Kind string `json:"kind"`
	// Name is the sender's game first name.
	Name string `json:"name"`
	// Recipe, Crafter and Note belong to a new order; Note may be empty.
	Recipe  int64  `json:"recipe,omitempty"`
	Crafter string `json:"crafter,omitempty"`
	Note    string `json:"note,omitempty"`
	// Order and Status belong to a move: the site's order id and accepted,
	// done, declined or cancelled.
	Order  int64  `json:"order,omitempty"`
	Status string `json:"status,omitempty"`
	// At is when the player did it.
	At int64  `json:"at"`
	By string `json:"by"`
	// Changed is when the officer's addon stored the record; it is part of the
	// fingerprint but not of the upload.
	Changed int64 `json:"-"`
}

// Fingerprint identifies this version of the record: every field the addon
// saves.
func (o GameOrder) Fingerprint() string {
	return fingerprint(o.UID, o.Kind, o.Name, o.Recipe, o.Crafter, o.Note, o.Order, o.Status, o.At, o.Changed, o.By)
}

// OrdersFromSavedVariables decodes ChronicleCompanionForeverDB.loot.Orders.
// Records without a Uid or a Kind are skipped.
func OrdersFromSavedVariables(src []byte) ([]GameOrder, error) {
	d, err := decodeSaved(src)
	return d.orders, err
}

func ordersFromDB(db *Table) []GameOrder {
	loot, _ := db.Get("loot").(*Table)
	var out []GameOrder
	for _, t := range tableList(loot.Get("Orders")) {
		o := GameOrder{
			UID:     luaText(t.Get("Uid")),
			Kind:    luaText(t.Get("Kind")),
			Name:    luaText(t.Get("Name")),
			At:      luaInt(t.Get("At")),
			Changed: luaInt(t.Get("Changed")),
			By:      luaText(t.Get("By")),
		}
		if o.UID == "" || o.Kind == "" {
			continue
		}
		// Only the fields of the record's kind go up.
		switch o.Kind {
		case OrderNew:
			o.Recipe = luaInt(t.Get("Recipe"))
			o.Crafter = luaText(t.Get("Crafter"))
			o.Note = luaText(t.Get("Note"))
		case OrderMove:
			o.Order = luaInt(t.Get("Order"))
			o.Status = luaText(t.Get("Status"))
		}
		out = append(out, o)
	}
	return out
}

// mergeOrders keeps one version per Uid: the most recently changed, so a stale
// copy of an account folder cannot undo a newer answer.
func mergeOrders(files map[string]*savedFile) map[string]GameOrder {
	out := map[string]GameOrder{}
	for _, f := range files {
		for _, o := range f.orders {
			old, ok := out[o.UID]
			if !ok || o.Changed > old.Changed || o.Changed == old.Changed && o.Fingerprint() > old.Fingerprint() {
				out[o.UID] = o
			}
		}
	}
	return out
}

// ordersAnswered reports whether a file holds order records and the site has a
// final answer for every one (the version the scan merged for its uid).
func ordersAnswered(orders []GameOrder, scan savedScan, sent map[string]string) bool {
	for _, o := range orders {
		if sent[orderKeyPrefix+o.UID] != scan.orders[o.UID].Fingerprint() {
			return false
		}
	}
	return len(orders) > 0
}

// orderResult is the site's answer for one record: besides the common fields,
// the site's order it created or changed. Status is created, updated,
// unchanged or rejected.
type orderResult struct {
	Result
	Order int64 `json:"order"`
}

// orderFinal reports whether the site answered a record for good.
func orderFinal(status string) bool {
	switch status {
	case "created", "updated", "unchanged", "rejected":
		return true
	}
	return false
}

func (c *api) postOrders(ctx context.Context, orders []GameOrder) ([]orderResult, error) {
	if len(orders) > MaxOrdersPerRequest {
		return nil, fmt.Errorf("cr loot: %d orders in one request", len(orders))
	}
	var out struct {
		Results []orderResult `json:"results"`
	}
	err := c.postJSON(ctx, "/api/loot/orders", struct {
		Orders []GameOrder `json:"orders"`
	}{orders}, &out)
	return out.Results, err
}

// noEndpoint reports whether err says the site has no such API yet: a site from
// before craft orders answers 404 (or 405) to POST /api/loot/orders, and one
// from before boss kills likewise to POST /api/loot/kills.
func noEndpoint(err error) bool {
	var httpErr *HTTPError
	return errors.As(err, &httpErr) && (httpErr.Status == http.StatusNotFound || httpErr.Status == http.StatusMethodNotAllowed)
}

// syncOrders uploads the craft order records taken in game whose uid is new or
// whose fingerprint differs from the version the site last answered for.
// changed reports that the site created or changed an order, so its sync
// answer is out of date. A site without the endpoint is not an error: its
// records wait, unanswered, until the site has it.
func (s *Service) syncOrders(ctx context.Context, c *api, scan savedScan, pr *passResult) (changed bool, err error) {
	orders := scan.orders
	sent := s.loadSent()
	dirty := false
	if scan.complete { // forget uids no file has any more
		for key := range sent {
			uid, ok := strings.CutPrefix(key, orderKeyPrefix)
			if !ok {
				continue
			}
			if _, ok := orders[uid]; !ok {
				delete(sent, key)
				dirty = true
			}
		}
	}
	var pending []GameOrder
	for uid, o := range orders {
		if sent[orderKeyPrefix+uid] != o.Fingerprint() {
			pending = append(pending, o)
		}
	}
	// In the order the players did them, so the site takes an order before the
	// answer to it.
	sort.Slice(pending, func(i, j int) bool {
		if pending[i].At != pending[j].At {
			return pending[i].At < pending[j].At
		}
		if pending[i].Changed != pending[j].Changed {
			return pending[i].Changed < pending[j].Changed
		}
		return pending[i].UID < pending[j].UID
	})

	created := 0
	for len(pending) > 0 {
		batch := pending[:min(len(pending), MaxOrdersPerRequest)]
		pending = pending[len(batch):]
		var results []orderResult
		if results, err = c.postOrders(ctx, batch); err != nil {
			if noEndpoint(err) {
				if !s.ordersMissing {
					s.ordersMissing = true
					s.cfg.Logger.Warn("the site has no craft orders API yet; orders taken in game wait", "err", err)
				}
				err = nil
				break
			}
			pr.fail(FeatureLoot, s.reason(err))
			break
		}
		s.ordersMissing = false
		pr.ok(FeatureLoot)
		byUID := make(map[string]orderResult, len(results))
		for i, r := range results {
			if r.UID == "" && i < len(batch) {
				r.UID = batch[i].UID // results are in order
			}
			byUID[r.UID] = r
		}
		for _, o := range batch {
			r, ok := byUID[o.UID]
			if !ok || !orderFinal(r.Status) {
				continue // no final answer: send again on the next pass
			}
			sent[orderKeyPrefix+o.UID] = o.Fingerprint()
			dirty = true
			switch r.Status {
			case "rejected":
				s.cfg.Logger.Warn("craft order rejected", "uid", o.UID, "kind", o.Kind, "name", o.Name, "error", r.Error)
			case "created", "updated":
				created++
				changed = true
				s.cfg.Logger.Info("craft order taken in game uploaded", "uid", o.UID, "kind", o.Kind, "name", o.Name,
					"status", r.Status, "order", r.Order)
			}
		}
		s.saveSent()
		dirty = false
	}
	if dirty {
		s.saveSent()
	}
	if created > 0 {
		pr.moved(FeatureLoot, created, NoteOrdersUploaded)
	}
	return changed, err
}
