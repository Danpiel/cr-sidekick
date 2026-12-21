package crloot

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Feature names: the keys of Status.Feature and of the features table in
// LootSync.lua (docs/cr-guild-sync.md).
const (
	FeatureLoot     = "loot"     // reserves to the game, awards to the site
	FeatureRoster   = "roster"   // roster changes seen in game, to the site
	FeatureBank     = "bank"     // guild bank tabs, money and log, to the site
	FeatureCalendar = "calendar" // the in-game guild calendar, to the site
	FeatureEvents   = "events"   // the site's upcoming events, to the game
	FeatureGameData = "gamedata" // what the addon sees of the game, to the site for the LibForever* libraries
)

// FeatureNames lists the features in display order.
var FeatureNames = []string{FeatureLoot, FeatureRoster, FeatureBank, FeatureCalendar, FeatureEvents, FeatureGameData}

// Features are the guild sync's switches. Sidekick writes them into
// LootSync.lua, so the addon can skip capturing what is off, and never uploads
// a switched-off feature. The app keeps the switches that are off, so a
// feature added later (GameData) is on for settings written before it.
type Features struct {
	Loot     bool `json:"loot"`
	Roster   bool `json:"roster"`
	Bank     bool `json:"bank"`
	Calendar bool `json:"calendar"`
	Events   bool `json:"events"`
	GameData bool `json:"gamedata"`
}

// ForMember is what a member's Sidekick (Me.Member, not an officer) does of the switches: the raids and reserves into
// the game (Loot, Events) and game data to the site. The guild's roster, bank and calendar are the officers', so the
// addon is told not to record them.
func (f Features) ForMember() Features {
	f.Roster, f.Bank, f.Calendar = false, false, false
	return f
}

// AllFeatures has every feature on, the default.
func AllFeatures() Features {
	return Features{Loot: true, Roster: true, Bank: true, Calendar: true, Events: true, GameData: true}
}

// On reports whether the named feature is on; unknown names are off.
func (f Features) On(name string) bool {
	switch name {
	case FeatureLoot:
		return f.Loot
	case FeatureRoster:
		return f.Roster
	case FeatureBank:
		return f.Bank
	case FeatureCalendar:
		return f.Calendar
	case FeatureEvents:
		return f.Events
	case FeatureGameData:
		return f.GameData
	}
	return false
}

// FeatureStatus is what one feature last did, for the settings window.
type FeatureStatus struct {
	// At is when data last moved for the feature in this run; zero if none has.
	At time.Time
	// Count is how much moved then, as Note says: awards uploaded, raids or
	// events written to the game, roster changes uploaded, bank tabs plus log
	// entries uploaded, calendar events uploaded, game data records stored.
	Count int
	// Note says what moved: one of the Note* constants.
	Note string
	// Err is the problem of the feature's last attempt, "" when it went fine:
	// a Reason*, possibly with a detail after a colon (see SplitReason).
	Err string
}

// Notes: what moved, in FeatureStatus.Note.
const (
	NoteRaidsWritten      = "raids_written"       // loot: Count raids written to LootSync.lua
	NoteAwardsUploaded    = "awards_uploaded"     // loot: Count awards the site took
	NoteRaidEditsUploaded = "raid_edits_uploaded" // loot: Count raids changed in game that the site took
	NoteSignupsUploaded   = "signups_uploaded"    // loot: Count signups taken in game that changed a raid on the site
	NoteOrdersUploaded    = "orders_uploaded"     // loot: Count craft order records taken in game that the site took
	NoteKillsUploaded     = "kills_uploaded"      // loot: Count boss kills seen in game that the site added or updated
	NoteEventsWritten     = "events_written"      // events: Count events written to LootSync.lua
	NoteRosterUploaded    = "roster_uploaded"     // roster: Count roster changes the site took
	NoteBankUploaded      = "bank_uploaded"       // bank: Count tabs plus log entries the site took
	NoteBankStale         = "bank_stale"          // bank: as bank_uploaded, but the site already had newer tabs
	NoteCalendarUploaded  = "calendar_uploaded"   // calendar: Count events in the uploaded calendar
	NoteCalendarStale     = "calendar_stale"      // calendar: the site already had a newer read
	NoteGameDataUploaded  = "gamedata_uploaded"   // gamedata: Count records in the game data buckets the site stored
)

// Reasons: the machine-readable problems and outcomes in Status.Message and
// FeatureStatus.Err. Some carry a detail after a colon ("http:502",
// "wrong_guild:Other Guild"); SplitReason separates it.
const (
	// ReasonOffline: the site could not be reached.
	ReasonOffline = "offline"
	// ReasonHTTP: the site answered an unexpected status; detail: the status code.
	ReasonHTTP = "http"
	// ReasonBadResponse: the site's answer could not be read.
	ReasonBadResponse = "bad_response"
	// ReasonWrite: LootSync.lua could not be written.
	ReasonWrite = "write"
	// ReasonWrongGuild: the site refused data of another guild (HTTP 422
	// wrong_guild); detail: the guild as the game shows it. Sidekick stops
	// sending that guild's data until it signs in again or restarts.
	ReasonWrongGuild = "wrong_guild"
	// ReasonOther: anything else; the log has the details.
	ReasonOther = "other"

	// Pairing outcomes, in Status.Message while disconnected. A pairing that
	// could not reach the site is ReasonOffline.

	// ReasonCanceled: the user canceled the sign-in.
	ReasonCanceled = "canceled"
	// ReasonDenied: the sign-in was refused on the site.
	ReasonDenied = "denied"
	// ReasonExpired: the code ran out before approval.
	ReasonExpired = "expired"
	// ReasonKeychain: the sign-in could not be saved in the OS keychain.
	ReasonKeychain = "keychain"
	// ReasonRevoked: the site revoked the sign-in; Sidekick disconnected.
	ReasonRevoked = "revoked"
)

// SplitReason splits "reason:detail" into its parts. Reasons never contain a
// colon; the detail may.
func SplitReason(s string) (reason, detail string) {
	reason, detail, _ = strings.Cut(s, ":")
	return reason, detail
}

// Notice is a notification for the user. The UI words it in its language.
type Notice struct {
	Kind   string
	Count  int
	Detail string
}

// Notice kinds.
const (
	// NoticeConnected: signed in. Detail: who approved, may be "".
	NoticeConnected = "connected"
	// NoticeConnectFailed: the sign-in could not reach the site. Detail: the host.
	NoticeConnectFailed = "connect_failed"
	// NoticeConnectDenied: the sign-in was refused on the site.
	NoticeConnectDenied = "connect_denied"
	// NoticeConnectExpired: the code ran out before approval.
	NoticeConnectExpired = "connect_expired"
	// NoticeKeychainFailed: the OS keychain refused. Detail: "save" or "delete".
	NoticeKeychainFailed = "keychain_failed"
	// NoticeSigninRevoked: the site revoked the sign-in; Sidekick disconnected.
	// Detail: the host.
	NoticeSigninRevoked = "signin_revoked"
	// NoticeAwardsUploaded: Count awards went up; once per run.
	NoticeAwardsUploaded = "awards_uploaded"
	// NoticeAwardsRejected: the site rejected Count awards for good. Detail:
	// the site's first reason, may be "".
	NoticeAwardsRejected = "awards_rejected"
	// NoticeRaidEditsRejected: the site rejected Count raid edits from the game
	// for good. Detail: the first reason.
	NoticeRaidEditsRejected = "raid_edits_rejected"
	// NoticeSignupsRejected: the site rejected Count raid signups taken in
	// game for good. Detail: the first reason.
	NoticeSignupsRejected = "signups_rejected"
	// NoticeKillsRejected: the site rejected Count boss kills seen in game
	// for good. Detail: the first reason.
	NoticeKillsRejected = "kills_rejected"
	// NoticeWrongGuild: the site refused data of another guild. Detail: the
	// guild as the game shows it. Once per guild per sign-in.
	NoticeWrongGuild = "wrong_guild"
)

// State is the connection's state.
type State int

const (
	StateDisconnected State = iota
	StatePairing
	StateConnected
	StateNotOfficer
	StateError
)

// String names the state.
func (s State) String() string {
	switch s {
	case StateDisconnected:
		return "disconnected"
	case StatePairing:
		return "pairing"
	case StateConnected:
		return "connected"
	case StateNotOfficer:
		return "not_officer"
	case StateError:
		return "error"
	}
	return fmt.Sprintf("state_%d", int(s))
}

// Status is what the UI shows.
type Status struct {
	State State
	// Name is who signed in, as the site knows them.
	Name string
	// Guild is the site's guild (GET /api/sidekick/me).
	Guild string
	// Member: connected as a guild member who is not an officer (Me.Member): raids, reserves and game data only.
	Member    bool
	LastSync  time.Time
	Raids     int // raids written to the game by the last sync
	HaveRaids bool
	// Code is the user code while pairing.
	Code string
	// Message is a Reason*: the problem in StateError, or the outcome of the
	// last pairing while disconnected ("" after a plain disconnect).
	Message string
	// Features are the switches of the last pass.
	Features Features
	// Feature holds every feature's status, keyed by the Feature* names.
	Feature map[string]FeatureStatus
}

// Connected reports whether a sign-in is in use (whatever its last result).
func (s Status) Connected() bool {
	return s.State == StateConnected || s.State == StateNotOfficer || s.State == StateError
}

// Label is a one-line English summary, for logs and as the UI's fallback.
func (s Status) Label() string {
	switch s.State {
	case StatePairing:
		if s.Code == "" {
			return "Connecting: waiting for a code…"
		}
		return "Code " + s.Code + ": confirm it in the browser…"
	case StateConnected:
		label := "Connected"
		if s.Name != "" {
			label += ": " + s.Name
		}
		if !s.LastSync.IsZero() {
			label += " · synced " + s.LastSync.Format("15:04")
		}
		if s.HaveRaids {
			label += fmt.Sprintf(" · raids: %d", s.Raids)
		}
		return label
	case StateNotOfficer:
		if s.Name != "" {
			return "Not an officer: " + s.Name
		}
		return "Not an officer"
	case StateError:
		return "Error: " + reasonText(s.Message)
	}
	if text := reasonText(s.Message); text != "" {
		r, size := utf8.DecodeRuneInString(text)
		return string(unicode.ToUpper(r)) + text[size:]
	}
	return "Not connected"
}

// reasonText is a short English text for a reason.
func reasonText(r string) string {
	reason, detail := SplitReason(r)
	switch reason {
	case ReasonOffline:
		return "no connection to the site"
	case ReasonHTTP:
		return "the site answered " + detail
	case ReasonBadResponse:
		return "unreadable answer from the site"
	case ReasonWrite:
		return "could not write " + LootSyncFile
	case ReasonWrongGuild:
		return "the site refuses data of guild " + detail
	case ReasonOther:
		return "see the log"
	case ReasonCanceled:
		return "connection canceled"
	case ReasonDenied:
		return "connection denied"
	case ReasonExpired:
		return "the code expired, connect again"
	case ReasonKeychain:
		return "could not save the sign-in"
	case ReasonRevoked:
		return "not connected: the sign-in was revoked on the site"
	}
	return r
}
