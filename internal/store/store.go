// Package store persists the uploader's settings and sign-in token.
package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"

	"github.com/Danpiel/cr-sidekick/internal/logformat"
	"github.com/Danpiel/cr-sidekick/internal/sidekick"
	"github.com/Danpiel/cr-sidekick/internal/tenant"
)

const keyringUser = "default"

// State is everything the uploader remembers between runs.
type State struct {
	// InstallationID is the stable identity Chronicle uses to manage this
	// Sidekick installation. It is generated once and reused across pairings.
	InstallationID string `json:"installation_id,omitempty"`
	// Tenant is the server chosen with --server or by pairing; empty means
	// the default tenant.
	Tenant tenant.Tenant `json:"tenant,omitempty"`
	// WoWPath is the single folder saved by older releases. It is read as a
	// fallback and cleared the next time the folder list changes.
	WoWPath string `json:"wow_path,omitempty"`
	// WoWPaths are user-selected WoW folders. Multiple clients can be watched
	// and routed independently by their realmlists.
	WoWPaths []string `json:"wow_paths,omitempty"`
	// WoWLogFormats are user-selected Chronicle parser formats by stable directory ID.
	// Directories without an override use Sidekick's locally detected best guess.
	WoWLogFormats map[string]logformat.LogFormat `json:"wow_log_formats,omitempty"`
	// WoWPathsSet distinguishes an explicitly managed, possibly empty folder list
	// from older state that should retain automatic-detection fallback behavior.
	WoWPathsSet bool `json:"wow_paths_set,omitempty"`
	// Config is the last valid server-managed config applied by Sidekick.
	Config sidekick.SidekickConfig `json:"config,omitempty"`
	// StartAtLoginInitialized records that Sidekick handled its start-at-login
	// default or migrated an existing installation. The operating-system entry
	// remains the source of truth, so users can disable it without Sidekick
	// turning it back on.
	StartAtLoginInitialized bool `json:"start_at_login_initialized,omitempty"`
	// Uploaded maps a log path to the size that has been uploaded.
	Uploaded map[string]int64 `json:"uploaded,omitempty"`
	// ArchiveGroups persist uploaded log groups until their retained files can
	// be deleted. The map key is the group's ID.
	ArchiveGroups map[string]ArchiveGroup `json:"archive_groups,omitempty"`
	// Logs is the upload ledger: it maps a log's content-keyed source id
	// (upload.Identify) to what Chronicle has of it. Unlike Uploaded, which is
	// keyed by path and forgotten when the file is renamed or moved, the ledger
	// is what keeps a log the server already has from being sent again.
	Logs map[string]Log `json:"logs,omitempty"`
	// AddonRequests are ChronicleCompanion RPC requests accepted from configured
	// WoW installations. They are persisted before the addon is acknowledged so
	// duplicate request records and Sidekick restarts are idempotent.
	AddonRequests map[string]AddonRequest `json:"addon_requests,omitempty"`
	// Issues are currently active, sanitized problems reported to Chronicle.
	Issues []sidekick.Issue `json:"issues,omitempty"`
	// LastReportURL is the most recent report, for the tray menu.
	LastReportURL string `json:"last_report_url,omitempty"`
	// CRLootServer is the Chain Reaction loot site CRLootSent and
	// CRLootUploaded belong to.
	CRLootServer string `json:"cr_loot_server,omitempty"`
	// CRLootSent maps each loot award uid to the fingerprint of the version
	// the site last accepted or rejected, so restarts do not resend it.
	CRLootSent map[string]string `json:"cr_loot_sent,omitempty"`
	// CRLootUploaded maps each part of the guild sync ("awards", "roster",
	// "bank", "calendar") to the modification time (Unix seconds) of the
	// newest addon SavedVariables file whose entries of that part the site all
	// answered: the uploaded table of LootSync.lua.
	CRLootUploaded map[string]int64 `json:"cr_loot_uploaded,omitempty"`
	// Language is the interface language, an i18n code; "" is English.
	Language string `json:"language,omitempty"`
	// AutoUploadOn lets logs leave this computer by themselves: at game exit, and
	// live. It is off until the user switches it on, whatever Chronicle's
	// per-folder settings say. Manual uploads work without it.
	AutoUploadOn bool `json:"auto_upload_on,omitempty"`
	// AutoUploadOff: the user switched automatic uploads off, so the first steps
	// do not ask for them. Before 0.41.0 they were on unless this was set.
	AutoUploadOff bool `json:"auto_upload_off,omitempty"`
	// AutoUploadOptIn records that the state went over to AutoUploadOn (or began
	// with it), so what 0.40.0 had on is carried over once only.
	AutoUploadOptIn bool `json:"auto_upload_opt_in,omitempty"`
	// LiveUploadOff keeps automatic uploads to the game's exit; without it the log
	// the game writes is streamed to Forever Logs during the game too.
	LiveUploadOff bool `json:"live_upload_off,omitempty"`
	// WarcraftLogsOn sends WoW Forever logs to Warcraft Logs too, through its Archon App.
	WarcraftLogsOn bool `json:"warcraftlogs_on,omitempty"`
	// WarcraftLogsMode is when they go there: "live" during the game, or after it (the
	// default when empty).
	WarcraftLogsMode string `json:"warcraftlogs_mode,omitempty"`
	// SetupHidden: the first steps on the window's first page were put away.
	SetupHidden bool `json:"setup_hidden,omitempty"`
	// CRFeaturesOff lists the guild sync features (crloot.Feature*) switched
	// off on this computer; every other feature is on.
	CRFeaturesOff []string `json:"cr_features_off,omitempty"`
	// SiteClientID is this Sidekick's own random id for the guild site's
	// news of addon releases (releasesignal.go), made once.
	SiteClientID string `json:"site_client_id,omitempty"`
	// AddonAutoUpdateOff stops Sidekick from updating the guild addon by
	// itself; the Update button still works.
	AddonAutoUpdateOff bool `json:"addon_auto_update_off,omitempty"`
	// SetupVersion is the version whose setup Sidekick last ran to leave the old
	// executable name (renamesetup.go); one that failed is not run again.
	SetupVersion string `json:"setup_version,omitempty"`
	// AppAutoUpdateOff stops Sidekick from installing a newer version of
	// itself and restarting; the Update button still works.
	AppAutoUpdateOff bool `json:"app_auto_update_off,omitempty"`
	// UploadTarget is where combat logs go: "foreverlogs" (Forever Logs, the default
	// when empty) or "chronicle".
	UploadTarget string `json:"upload_target,omitempty"`
	// ForeverLogsGuildID files Forever Logs reports under this guild; 0 is a
	// personal log. ForeverLogsGuildSet tells a chosen personal log from never chosen.
	ForeverLogsGuildID  int64 `json:"foreverlogs_guild_id,omitempty"`
	ForeverLogsGuildSet bool  `json:"foreverlogs_guild_set,omitempty"`
	// ForeverLogsGuilds are the signed-in account's guilds on Forever Logs, as last read.
	ForeverLogsGuilds []ForeverLogsGuild `json:"foreverlogs_guilds,omitempty"`
}

// EffectiveConfig returns the valid config currently applied. Older state files
// have no config, so they use the default configuration.
func (s State) EffectiveConfig() sidekick.SidekickConfig {
	if s.Config.Validate() == nil {
		return s.Config
	}
	return sidekick.DefaultConfig()
}

// EffectiveConfigHash computes the hash of the config currently applied.
func (s State) EffectiveConfigHash() string {
	hash, err := sidekick.HashConfig(s.EffectiveConfig())
	if err != nil {
		return ""
	}
	return hash
}

// ArchiveSnapshot pairs one pending combat log with its immutable optional artifacts.
type ArchiveSnapshot struct {
	CombatPath      string `json:"combat_path"`
	StoragePath     string `json:"storage_path,omitempty"`
	CollectionsPath string `json:"collections_path,omitempty"`
}

// ArchiveGroup is one retained play session and its Chronicle log group.
type ArchiveGroup struct {
	Snapshot         *ArchiveSnapshot `json:"snapshot,omitempty"`
	ID               string           `json:"id"`
	InstallDirectory string           `json:"install_directory"`
	InstallID        string           `json:"install_id"`
	// SourceKey distinguishes independently appended streams within one install,
	// such as ChronicleCompanion's per-character 1.12a files.
	SourceKey string `json:"source_key,omitempty"`
	// ManualUpload identifies groups created by an explicit in-game request.
	// Automatic game-exit uploads must never append to these reports.
	ManualUpload bool   `json:"manual_upload,omitempty"`
	LogID        string `json:"log_id,omitempty"`
	ReportURL    string `json:"report_url,omitempty"`
	// UploadID and ChunkSequence identify append chunks. They are persisted
	// before an append starts so retrying the same snapshot is idempotent.
	UploadID      string    `json:"upload_id,omitempty"`
	ChunkSequence int       `json:"chunk_sequence,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	LastExitAt    time.Time `json:"last_exit_at,omitempty"`
	LastSuccessAt time.Time `json:"last_success_at,omitempty"`
	DeleteAfter   time.Time `json:"delete_after,omitempty"`
	Pending       bool      `json:"pending,omitempty"`
	Files         []string  `json:"files,omitempty"`
}

// AddonRequest is one durable ChronicleCompanion RPC request.
type AddonRequest struct {
	ID               string          `json:"id"`
	Method           string          `json:"method,omitempty"`
	InstallDirectory string          `json:"install_directory"`
	ArchiveBasename  string          `json:"archive_basename"`
	ArchiveGroupID   string          `json:"archive_group_id,omitempty"`
	State            string          `json:"state"`
	Message          string          `json:"message,omitempty"`
	LogID            string          `json:"log_id,omitempty"`
	ReportURL        string          `json:"report_url,omitempty"`
	Instances        []AddonInstance `json:"instances,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	LastRetryAt      time.Time       `json:"last_retry_at,omitempty"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

// AddonInstance is one parsed Chronicle instance published to the addon.
type AddonInstance struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Log is one entry of the upload ledger.
type Log struct {
	// Size is how many bytes of the log reached the server.
	Size int64 `json:"size"`
	// ReportURL is where it can be viewed.
	ReportURL string `json:"report_url,omitempty"`
	// At is when the entry was last written. The oldest entries are dropped
	// once the ledger is full.
	At time.Time `json:"at"`
}

// LedgerMax bounds the ledger: one entry is kept per log file ever uploaded,
// which is a handful per play session, so the state file cannot grow forever.
const LedgerMax = 1000

// RecordLog adds or replaces the ledger entry for a source id, dropping the
// oldest entries once the ledger is full.
func (s *State) RecordLog(id string, l Log) {
	if s.Logs == nil {
		s.Logs = map[string]Log{}
	}
	s.Logs[id] = l
	for len(s.Logs) > LedgerMax {
		oldest, at := "", time.Time{}
		for k, v := range s.Logs {
			if oldest == "" || v.At.Before(at) {
				oldest, at = k, v.At
			}
		}
		delete(s.Logs, oldest)
	}
}

// Store is a JSON file on disk.
type Store struct {
	path string
	mu   sync.Mutex
	st   State
}

// Open loads the state file at path, or starts empty.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.st); err != nil {
		// A corrupt file must not stop the uploader; start over.
		s.st = State{}
	}
	return s, nil
}

// Get returns a copy of the state.
func (s *Store) Get() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.st
	cp.WoWPaths = append([]string(nil), s.st.WoWPaths...)
	cp.WoWLogFormats = make(map[string]logformat.LogFormat, len(s.st.WoWLogFormats))
	for k, v := range s.st.WoWLogFormats {
		cp.WoWLogFormats[k] = v
	}
	cp.AddonRequests = make(map[string]AddonRequest, len(s.st.AddonRequests))
	for k, v := range s.st.AddonRequests {
		v.Instances = append([]AddonInstance(nil), v.Instances...)
		cp.AddonRequests[k] = v
	}
	cp.Issues = append([]sidekick.Issue(nil), s.st.Issues...)
	cp.ArchiveGroups = make(map[string]ArchiveGroup, len(s.st.ArchiveGroups))
	for k, v := range s.st.ArchiveGroups {
		if v.Snapshot != nil {
			snapshot := *v.Snapshot
			v.Snapshot = &snapshot
		}
		v.Files = append([]string(nil), v.Files...)
		cp.ArchiveGroups[k] = v
	}
	cp.Uploaded = make(map[string]int64, len(s.st.Uploaded))
	for k, v := range s.st.Uploaded {
		cp.Uploaded[k] = v
	}
	cp.Logs = make(map[string]Log, len(s.st.Logs))
	for k, v := range s.st.Logs {
		cp.Logs[k] = v
	}
	cp.CRLootSent = make(map[string]string, len(s.st.CRLootSent))
	for k, v := range s.st.CRLootSent {
		cp.CRLootSent[k] = v
	}
	cp.CRLootUploaded = make(map[string]int64, len(s.st.CRLootUploaded))
	for k, v := range s.st.CRLootUploaded {
		cp.CRLootUploaded[k] = v
	}
	cp.CRFeaturesOff = append([]string(nil), s.st.CRFeaturesOff...)
	return cp
}

// Update applies fn and saves. The in-memory state changes only after the
// replacement file is durable enough to rename, so callers never observe an
// update that returned an error as committed.
func (s *Store) Update(fn func(*State)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	before, err := json.Marshal(s.st)
	if err != nil {
		return err
	}
	var next State
	if err := json.Unmarshal(before, &next); err != nil {
		return err
	}
	fn(&next)
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	// A failed directory sync must not authorize callers to clear source data.
	if runtime.GOOS != "windows" {
		dir, err := os.Open(filepath.Dir(s.path))
		if err != nil {
			return err
		}
		syncErr := dir.Sync()
		closeErr := dir.Close()
		if syncErr != nil {
			return syncErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	s.st = next
	return nil
}

// LoadToken reads OAuth credentials from the OS keychain. Raw bearer tokens
// from older development builds are accepted as non-expiring access tokens.
func LoadToken() (*oauth2.Token, error) {
	encoded, err := secret(keyringUser)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeToken(encoded)
}

// SaveToken stores OAuth credentials in the OS keychain.
func SaveToken(token *oauth2.Token) error {
	encoded, err := encodeToken(token)
	if err != nil {
		return err
	}
	return setSecret(keyringUser, encoded)
}

// SaveAccessToken stores a non-expiring bearer token for local development.
func SaveAccessToken(token string) error {
	return SaveToken(&oauth2.Token{AccessToken: token, TokenType: "Bearer"})
}

func encodeToken(token *oauth2.Token) (string, error) {
	if token == nil || token.AccessToken == "" {
		return "", errors.New("cannot save empty OAuth token")
	}
	encoded, err := json.Marshal(token)
	return string(encoded), err
}

func decodeToken(encoded string) (*oauth2.Token, error) {
	var token oauth2.Token
	if err := json.Unmarshal([]byte(encoded), &token); err != nil {
		// Before OAuth device authorization, Sidekick stored a raw bearer token.
		// Preserve that format for development tokens and a smooth upgrade.
		if encoded != "" {
			return &oauth2.Token{AccessToken: encoded, TokenType: "Bearer"}, nil
		}
		return nil, err
	}
	if token.AccessToken == "" {
		return nil, errors.New("saved OAuth token has no access token")
	}
	return &token, nil
}

// DeleteToken removes the OAuth credentials from the OS keychain.
func DeleteToken() error {
	return deleteSecret(keyringUser)
}

// crLootKeyringUser is the keychain entry of the Chain Reaction loot sign-in,
// separate from Chronicle's so neither sign-in touches the other.
const crLootKeyringUser = "cr-loot"

// LoadCRLootCredentials reads the loot sign-in, or "" when there is none.
func LoadCRLootCredentials() (string, error) {
	value, err := secret(crLootKeyringUser)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	return value, err
}

// SaveCRLootCredentials stores the loot sign-in.
func SaveCRLootCredentials(value string) error {
	return setSecret(crLootKeyringUser, value)
}

// DeleteCRLootCredentials removes the loot sign-in.
func DeleteCRLootCredentials() error {
	return deleteSecret(crLootKeyringUser)
}

// ForeverLogsGuild is a guild the Forever Logs account belongs to.
type ForeverLogsGuild struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// foreverLogsKeyringUser is the keychain entry of the Forever Logs sign-in.
const foreverLogsKeyringUser = "foreverlogs"

// LoadForeverLogsCredentials reads the Forever Logs sign-in, or "" when there is none.
func LoadForeverLogsCredentials() (string, error) {
	value, err := secret(foreverLogsKeyringUser)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	return value, err
}

// SaveForeverLogsCredentials stores the Forever Logs sign-in.
func SaveForeverLogsCredentials(value string) error {
	return setSecret(foreverLogsKeyringUser, value)
}

// DeleteForeverLogsCredentials removes the Forever Logs sign-in.
func DeleteForeverLogsCredentials() error {
	return deleteSecret(foreverLogsKeyringUser)
}
