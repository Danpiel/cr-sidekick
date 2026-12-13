package crloot

import "github.com/Danpiel/cr-sidekick/internal/store"

// StoreLedger keeps the award fingerprints and the upload times in Sidekick's
// state.json. They belong to one site: another server starts from an empty
// ledger.
type StoreLedger struct{ Store *store.Store }

// Load returns a copy of the fingerprints recorded for server.
func (l StoreLedger) Load(server string) map[string]string {
	st := l.Store.Get()
	out := map[string]string{}
	if st.CRLootServer != server {
		return out
	}
	for uid, fp := range st.CRLootSent {
		out[uid] = fp
	}
	return out
}

// Save replaces the recorded fingerprints with sent, for server.
func (l StoreLedger) Save(server string, sent map[string]string) error {
	copied := make(map[string]string, len(sent))
	for uid, fp := range sent {
		copied[uid] = fp
	}
	return l.Store.Update(func(s *store.State) {
		if s.CRLootServer != server {
			s.CRLootUploaded = nil // another site's
		}
		s.CRLootServer = server
		s.CRLootSent = copied
	})
}

// Keys of store.State.CRLootUploaded.
const (
	uploadedAwards   = "awards"
	uploadedRoster   = "roster"
	uploadedBank     = "bank"
	uploadedCalendar = "calendar"
	uploadedRaids    = "raids"
	uploadedSignups  = "signups"
	uploadedOrders   = "orders"
	uploadedKills    = "kills"
)

// LoadUploaded returns the upload times recorded for server.
func (l StoreLedger) LoadUploaded(server string) Uploaded {
	st := l.Store.Get()
	if st.CRLootServer != server {
		return Uploaded{}
	}
	u := st.CRLootUploaded
	return Uploaded{Awards: u[uploadedAwards], Roster: u[uploadedRoster], Bank: u[uploadedBank], Calendar: u[uploadedCalendar],
		Raids: u[uploadedRaids], Signups: u[uploadedSignups], Orders: u[uploadedOrders], Kills: u[uploadedKills]}
}

// SaveUploaded replaces the recorded upload times with up, for server.
func (l StoreLedger) SaveUploaded(server string, up Uploaded) error {
	return l.Store.Update(func(s *store.State) {
		if s.CRLootServer != server {
			s.CRLootSent = nil // another site's
		}
		s.CRLootServer = server
		s.CRLootUploaded = map[string]int64{
			uploadedAwards: up.Awards, uploadedRoster: up.Roster, uploadedBank: up.Bank, uploadedCalendar: up.Calendar,
			uploadedRaids: up.Raids, uploadedSignups: up.Signups, uploadedOrders: up.Orders, uploadedKills: up.Kills,
		}
	})
}
