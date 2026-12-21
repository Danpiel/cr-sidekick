// Package crloot carries Chain Reaction guild data between the guild site
// (cr.danpiel.net) and the Chain Reaction Companion addon (its folder is
// ChainReactionCompanion, ChronicleCompanionForever before the rename): the site's
// reserves and upcoming events go into the addon's LootSync.lua, and the loot
// awards, roster changes, guild bank and guild calendar the addon saves go
// back to the site, as does the game data the addon records for the
// LibForever* libraries. It has its own sign-in, separate from Chronicle's. The
// contracts are docs/cr-loot-sync.md, docs/cr-guild-sync.md and
// docs/cr-gamedata.md.
//
// Every text it hands to the UI is machine-readable English (State, Reason*,
// Note*, Notice kinds); the UI words it in its own language.
package crloot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/addon"
)

// DefaultServer is the Chain Reaction guild site.
const DefaultServer = "https://cr.danpiel.net"

// DefaultInterval is how often Sidekick syncs while connected.
const DefaultInterval = time.Minute

// NormalizeServer checks a site URL and drops its trailing slash. Empty means
// DefaultServer.
func NormalizeServer(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultServer, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%q is not a site URL like %s", raw, DefaultServer)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// Credentials are the site sign-in kept in the OS keychain. Server binds the
// token to the site that issued it, so it is never sent anywhere else.
type Credentials struct {
	Server string `json:"server"`
	Token  string `json:"access_token"`
	Name   string `json:"name,omitempty"`
}

// Keychain reads and writes the one keychain entry holding Credentials as JSON.
// Load returns "" when there is none.
type Keychain struct {
	Load   func() (string, error)
	Save   func(string) error
	Delete func() error
}

// Ledger persists what the site last answered for, so restarts do not resend:
// per loot award uid the award's fingerprint, under keys starting with
// "raidedit:", "signup:", "order:" and "kill:" those of the raid edits, the
// signups, the craft order records and the boss kills taken in game, under
// keys starting with "guild:", the guild data (roster and bank log
// fingerprints, the At of the last bank and calendar per guild), and under
// keys starting with "gamedata:" the game data buckets' hashes and times.
// Next to it, the upload times LootSync.lua reports (Uploaded).
type Ledger interface {
	Load(server string) map[string]string
	Save(server string, sent map[string]string) error
	LoadUploaded(server string) Uploaded
	SaveUploaded(server string, up Uploaded) error
}

// Ledger keys of the guild data. Award uids never start with "guild:".
const (
	guildKeyPrefix    = "guild:"
	rosterKeyPrefix   = guildKeyPrefix + "roster:"
	bankLogKeyPrefix  = guildKeyPrefix + "banklog:"
	bankKeyPrefix     = guildKeyPrefix + "bank:"
	calendarKeyPrefix = guildKeyPrefix + "calendar:"
)

// Config wires a Service.
type Config struct {
	// Server is the normalized site URL (NormalizeServer).
	Server   string
	Keychain Keychain
	// Ledger persists what was sent; nil keeps it in memory only.
	Ledger Ledger
	// Installs lists the configured WoW Forever folders.
	Installs func() []string
	// Features returns the switches, read at the start of every pass; nil
	// means all on. Call SyncNow after changing them.
	Features   func() Features
	HTTP       *http.Client
	DeviceName string
	Version    string
	Interval   time.Duration
	// Notify shows a notification: see the Notice* kinds.
	Notify   func(Notice)
	OnStatus func(Status)
	Logger   *slog.Logger
	Now      func() time.Time
}

// Service runs the sync.
type Service struct {
	cfg  Config
	http *http.Client
	wake chan struct{}

	mu         sync.Mutex
	creds      *Credentials
	gen        int // bumped whenever creds change
	pairing    bool
	pairCancel context.CancelFunc
	pairCode   string
	pairMsg    string
	state      State
	name       string
	guild      string
	member     bool // connected as a member who is not an officer (Status.Member)
	lastSync   time.Time
	raids      int
	haveRaids  bool
	errMsg     string
	features   Features
	feature    map[string]FeatureStatus

	// Owned by Sync, which runs one pass at a time.
	syncMu         sync.Mutex
	syncGen        int
	etag           string
	last           *SyncResponse
	content        []byte
	sum            string
	rendered       Features          // the switches content was rendered with
	renderedUp     Uploaded          // the upload times content was rendered with
	written        map[string]string // feature → hash of its part last written to the game
	me             *Me
	files          map[string]*savedFile
	sent           map[string]string
	uploaded       *Uploaded       // loaded from the Ledger on first use
	wrongGuild     map[string]bool // guilds the site refused, for this sign-in
	notifiedUpload bool
	// raidsStale: the site took a raid edit, a signup, a craft order or a boss
	// kill after the last sync answer, which so does not show it yet.
	raidsStale bool
	// ordersMissing: the site answered 404 to the last craft orders upload; the
	// warning is logged once per stretch of such answers.
	ordersMissing bool
	// killsMissing is the same for the boss kills upload.
	killsMissing bool
	// The game data upload: when each bucket was last tried in this run (its
	// ten minutes count from then, too), when to ask a site that had no game
	// data API again, whether that was logged, and the notices logged once.
	gameTried   map[string]time.Time
	gameRetry   time.Time
	gameMissing bool
	gameLogged  map[string]bool
}

// New loads the saved sign-in and returns an idle Service; call Run.
func New(cfg Config) *Service {
	if cfg.Server == "" {
		cfg.Server = DefaultServer
	}
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.Notify == nil {
		cfg.Notify = func(Notice) {}
	}
	if cfg.OnStatus == nil {
		cfg.OnStatus = func(Status) {}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Installs == nil {
		cfg.Installs = func() []string { return nil }
	}
	client := cfg.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	s := &Service{cfg: cfg, http: client, wake: make(chan struct{}, 1), files: map[string]*savedFile{}}
	s.features = s.currentFeatures()
	s.resetFeatureStatus()
	s.loadCredentials()
	return s
}

func (s *Service) currentFeatures() Features {
	if s.cfg.Features == nil {
		return AllFeatures()
	}
	return s.cfg.Features()
}

// resetFeatureStatus forgets what the features did; the caller holds mu or
// owns s.
func (s *Service) resetFeatureStatus() {
	s.feature = make(map[string]FeatureStatus, len(FeatureNames))
	for _, name := range FeatureNames {
		s.feature[name] = FeatureStatus{}
	}
}

func (s *Service) loadCredentials() {
	if s.cfg.Keychain.Load == nil {
		return
	}
	raw, err := s.cfg.Keychain.Load()
	if err != nil {
		s.cfg.Logger.Warn("load loot sign-in", "err", err)
		return
	}
	if raw == "" {
		return
	}
	var c Credentials
	if err := json.Unmarshal([]byte(raw), &c); err != nil || c.Token == "" {
		s.cfg.Logger.Warn("loot sign-in in the keychain is unreadable; connect again")
		return
	}
	if c.Server != s.cfg.Server {
		s.cfg.Logger.Info("loot sign-in belongs to another site; connect again", "saved", c.Server, "server", s.cfg.Server)
		return
	}
	s.creds = &c
	s.state = StateConnected
	s.name = c.Name
}

// Host is the site's host name, for menu labels.
func (s *Service) Host() string {
	if u, err := url.Parse(s.cfg.Server); err == nil && u.Host != "" {
		return u.Host
	}
	return s.cfg.Server
}

// Status returns the current status.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	feature := make(map[string]FeatureStatus, len(s.feature))
	for name, st := range s.feature {
		feature[name] = st
	}
	st := Status{Features: s.features, Feature: feature}
	switch {
	case s.pairing:
		st.State, st.Code = StatePairing, s.pairCode
	case s.creds == nil:
		st.State, st.Message = StateDisconnected, s.pairMsg
	default:
		st.State, st.Name, st.Guild, st.Message = s.state, s.name, s.guild, s.errMsg
		st.Member = s.member && s.state == StateConnected
		st.LastSync, st.Raids, st.HaveRaids = s.lastSync, s.raids, s.haveRaids
	}
	return st
}

func (s *Service) publish() { s.cfg.OnStatus(s.Status()) }

// Run syncs now, then every Interval and on SyncNow, until ctx ends.
func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(s.cfg.Interval)
	defer ticker.Stop()
	for {
		s.Sync(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.wake:
		}
	}
}

// SyncNow asks Run for a pass without waiting for the next tick.
func (s *Service) SyncNow() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) api(creds *Credentials) *api {
	return &api{base: s.cfg.Server, token: creds.Token, userAgent: s.userAgent(), http: s.http}
}

// userAgent names Sidekick to the site with its version and system, and the addon of the first Forever install that
// has it, so the site's owners see that the updates reach everyone (the site's /tools):
// "ChronicleSidekick/0.34.0 (windows; amd64) ChainReactionCompanion/1.13.0". A development copy of the addon (a link
// or a git checkout) has the comment "(dev)"; the addon's product has no version when no install has the addon, or
// its toc none. A development build of Sidekick names itself without a version. Read anew for every pass: an update of
// the addon shows on the site within a minute.
func (s *Service) userAgent() string {
	ua := "ChronicleSidekick"
	if s.cfg.Version != "" {
		ua += "/" + s.cfg.Version
	}
	ua += " (" + runtime.GOOS + "; " + runtime.GOARCH + ") ChainReactionCompanion/"
	if s.cfg.Installs == nil {
		return ua
	}
	for _, dir := range s.cfg.Installs() {
		if in, ok := addon.Find(dir); ok {
			ua += in.Version
			if in.Dev {
				ua += " (dev)"
			}
			break
		}
	}
	return ua
}

// passResult collects what the features did in one pass, applied to the
// status at its end.
type passResult struct {
	tried map[string]bool
	errs  map[string]string
	moves map[string]FeatureStatus
	now   func() time.Time
}

func newPassResult(now func() time.Time) *passResult {
	return &passResult{tried: map[string]bool{}, errs: map[string]string{}, moves: map[string]FeatureStatus{}, now: now}
}

// ok records an attempt that went fine.
func (p *passResult) ok(feature string) { p.tried[feature] = true }

// fail records a failed attempt; the first problem of a pass is kept.
func (p *passResult) fail(feature, reason string) {
	p.tried[feature] = true
	if p.errs[feature] == "" {
		p.errs[feature] = reason
	}
}

// moved records data that moved for a feature.
func (p *passResult) moved(feature string, count int, note string) {
	p.moves[feature] = FeatureStatus{At: p.now(), Count: count, Note: note}
}

// Sync runs one pass: who is connected, reserves and events in, awards and
// guild data out. It does nothing while disconnected.
func (s *Service) Sync(ctx context.Context) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	features := s.currentFeatures()
	s.mu.Lock()
	creds, gen := s.creds, s.gen
	s.features = features
	s.mu.Unlock()
	if creds == nil {
		s.publish()
		return
	}
	if gen != s.syncGen {
		s.syncGen = gen
		s.etag, s.last, s.content, s.sum, s.me = "", nil, nil, "", nil
		s.written, s.wrongGuild = nil, nil
	}
	pr := newPassResult(s.cfg.Now)
	err := s.pass(ctx, s.api(creds), features, pr)
	if ctx.Err() != nil {
		return
	}
	s.finish(creds, err, features, pr)
}

func authError(err error) bool {
	return errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrForbidden)
}

func (s *Service) pass(ctx context.Context, c *api, f Features, pr *passResult) error {
	// Who is connected: once per sign-in, and on every pass while the site
	// says they are not an officer, so a promotion is picked up.
	if s.me == nil || !s.me.Officer {
		me, err := c.me(ctx)
		if err != nil {
			return err
		}
		s.me = &me
		if !me.Officer && !me.Member {
			return ErrForbidden
		}
	}
	// A member's Sidekick (not an officer): the raids and reserves into the
	// game and game data to the site; the officers' uploads are not its.
	officer := s.me.Officer
	if !officer {
		f = f.ForMember()
	}
	first := s.syncReserves(ctx, c, f, pr)
	if authError(first) {
		return first
	}
	var scan savedScan
	if f.Loot || f.Roster || f.Bank || f.Calendar || f.GameData {
		scan = s.scanSaved(f)
	}
	if f.Loot && officer {
		if err := s.syncAwards(ctx, c, scan, pr); err != nil && (first == nil || authError(err)) {
			first = err
		}
		if authError(first) {
			return first
		}
		changed, err := s.syncRaidEdits(ctx, c, scan, pr)
		if err != nil && (first == nil || authError(err)) {
			first = err
		}
		if authError(first) {
			return first
		}
		signedUp, err := s.syncSignups(ctx, c, scan, pr)
		if err != nil && (first == nil || authError(err)) {
			first = err
		}
		if authError(first) {
			return first
		}
		ordered, err := s.syncOrders(ctx, c, scan, pr)
		if err != nil && (first == nil || authError(err)) {
			first = err
		}
		if authError(first) {
			return first
		}
		killed, err := s.syncKills(ctx, c, scan, pr)
		if err != nil && (first == nil || authError(err)) {
			first = err
		}
		if authError(first) {
			return first
		}
		if changed || signedUp || ordered || killed {
			// The site took raids changed, signups, craft orders or boss kills
			// taken in game: its answer of this pass is out of date (a kill takes
			// its boss's loot off the later raids of the lockout). Ask again, so
			// LootSync.lua shows them before uploaded.raids, .signups, .orders and
			// .kills tell the addon the site has them.
			s.raidsStale = true
			edited := pr.moves[FeatureLoot]
			if err := s.syncReserves(ctx, c, f, pr); err != nil && (first == nil || authError(err)) {
				first = err
			}
			pr.moves[FeatureLoot] = edited // the status tells of the uploads, not of the raids they changed
			if authError(first) {
				return first
			}
		}
	}
	if officer {
		if err := s.syncGuild(ctx, c, f, scan, pr); err != nil {
			return err // 401 or 403
		}
	}
	if f.GameData {
		if err := s.syncGameData(ctx, c, scan, pr); err != nil {
			return err // 401 or 403
		}
	}
	// New upload times: rewrite LootSync.lua from the last answer, so the
	// next /reload shows them.
	if s.noteUploaded(f, scan) && s.last != nil {
		s.render(f)
		if err := s.write(f, pr); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// finish turns a pass's error into the status.
func (s *Service) finish(creds *Credentials, err error, f Features, pr *passResult) {
	revoked := false
	s.mu.Lock()
	if s.creds != creds { // disconnected or reconnected meanwhile
		s.mu.Unlock()
		s.publish()
		return
	}
	if s.me != nil {
		if s.me.Name != "" {
			s.name = s.me.Name
		}
		s.guild = s.me.Guild
		s.member = !s.me.Officer && s.me.Member
	}
	for _, name := range FeatureNames {
		st := s.feature[name]
		if m, ok := pr.moves[name]; ok {
			st.At, st.Count, st.Note = m.At, m.Count, m.Note
		}
		if !f.On(name) {
			st.Err = ""
		} else if pr.tried[name] {
			st.Err = pr.errs[name]
		}
		s.feature[name] = st
	}
	switch {
	case err == nil:
		s.state, s.errMsg = StateConnected, ""
	case errors.Is(err, ErrUnauthorized):
		s.cfg.Logger.Warn("loot sign-in was revoked on the site; connect again")
		if s.cfg.Keychain.Delete != nil {
			if derr := s.cfg.Keychain.Delete(); derr != nil {
				s.cfg.Logger.Error("delete revoked loot sign-in", "err", derr)
			}
		}
		s.creds = nil
		s.gen++
		s.pairMsg = ReasonRevoked
		s.resetFeatureStatus()
		revoked = true
	case errors.Is(err, ErrForbidden):
		s.state, s.errMsg = StateNotOfficer, ""
	default:
		s.cfg.Logger.Warn("loot sync", "err", err)
		s.state, s.errMsg = StateError, s.reason(err)
	}
	s.mu.Unlock()
	if revoked {
		s.cfg.Notify(Notice{Kind: NoticeSigninRevoked, Detail: s.Host()})
	}
	s.publish()
}

// writeError is a failure to write LootSync.lua.
type writeError struct{ err error }

func (e *writeError) Error() string { return "write LootSync.lua: " + e.err.Error() }
func (e *writeError) Unwrap() error { return e.err }

// reason is the Reason* of an error.
func (s *Service) reason(err error) string {
	var httpErr *HTTPError
	var wErr *writeError
	var netErr net.Error
	var urlErr *url.Error
	switch {
	case errors.As(err, &wErr):
		return ReasonWrite
	case errors.As(err, &httpErr):
		return ReasonHTTP + ":" + strconv.Itoa(httpErr.Status)
	case errors.Is(err, errBadResponse):
		return ReasonBadResponse
	case errors.As(err, &netErr), errors.As(err, &urlErr):
		return ReasonOffline
	}
	return ReasonOther
}

func (s *Service) syncReserves(ctx context.Context, c *api, f Features, pr *passResult) error {
	etag := s.etag
	if s.last == nil {
		etag = ""
	}
	out, newETag, notModified, err := c.sync(ctx, etag)
	if err != nil {
		if authError(err) {
			return err
		}
		// Keep the files current with the last answer: an addon update puts
		// its stub back, and the switches may have changed.
		if s.last != nil {
			s.render(f)
			_ = s.write(f, pr)
		}
		return err
	}
	if !notModified {
		s.last, s.etag, s.content = out, newETag, nil
	} else if s.last == nil {
		return fmt.Errorf("%w: 304 to an unconditional request", errBadResponse)
	}
	s.raidsStale = false // this answer came after every raid edit the site took
	s.render(f)
	raids, _ := lootSyncParts(s.last, f)
	s.mu.Lock()
	s.lastSync, s.raids, s.haveRaids = s.cfg.Now(), len(raids), true
	s.mu.Unlock()
	return s.write(f, pr)
}

// render renders the last answer when it, the switches or the upload times
// changed.
func (s *Service) render(f Features) {
	up := s.loadUploaded()
	if s.content == nil || s.rendered != f || s.renderedUp != up {
		s.content, s.sum = RenderLootSync(s.cfg.Server, s.last, f, up)
		s.rendered, s.renderedUp = f, up
	}
}

// write puts the last answer into every install with the addon and records,
// for loot and events, what moved into the game.
func (s *Service) write(f Features, pr *passResult) error {
	current, err := s.writeFiles()
	for _, name := range []string{FeatureLoot, FeatureEvents} {
		if !f.On(name) {
			continue
		}
		if err != nil {
			pr.fail(name, ReasonWrite)
		} else {
			pr.ok(name)
		}
	}
	if current == 0 {
		return err
	}
	if s.written == nil {
		s.written = map[string]string{}
	}
	raids, events := lootSyncParts(s.last, f)
	for _, part := range []struct {
		name, sum, note string
		count           int
	}{
		{FeatureLoot, partSHA256(raids), NoteRaidsWritten, len(raids)},
		{FeatureEvents, partSHA256(events), NoteEventsWritten, len(events)},
	} {
		if f.On(part.name) && s.written[part.name] != part.sum {
			s.written[part.name] = part.sum
			pr.moved(part.name, part.count, part.note)
		}
	}
	return err
}

// writeFiles puts the last answer into every Forever install with the addon.
// current counts the installs whose file now holds it.
func (s *Service) writeFiles() (current int, first error) {
	for _, dir := range s.cfg.Installs() {
		written, err := WriteLootSync(dir, s.content, s.sum)
		if err != nil {
			s.cfg.Logger.Warn("write LootSync.lua", "path", LootSyncPath(dir), "err", err)
			if first == nil {
				first = &writeError{err}
			}
			continue
		}
		if written {
			s.cfg.Logger.Info("wrote LootSync.lua", "path", LootSyncPath(dir), "sha256", s.sum)
		}
		if info, err := os.Stat(filepath.Dir(LootSyncPath(dir))); err == nil && info.IsDir() {
			current++
		}
	}
	return current, first
}

// scanSaved reads the SavedVariables files whose size or time changed and
// merges every file's data. With the game data switch on, a WoW Forever
// install's files give their game data buckets too.
func (s *Service) scanSaved(f Features) savedScan {
	complete := true
	seen := map[string]bool{}
	for _, dir := range s.cfg.Installs() {
		var game *gameInstall
		if f.GameData {
			game = s.gameInstallOf(dir)
		}
		paths, ok := savedVariablesPaths(dir)
		if !ok {
			complete = false
			// Keep the cached data of a folder that cannot be listed now.
			prefix := filepath.Join(dir, "WTF", "Account") + string(filepath.Separator)
			for path := range s.files {
				if strings.HasPrefix(path, prefix) {
					seen[path] = true
				}
			}
		}
		for _, path := range paths {
			seen[path] = true
			if !s.readSaved(path, game) {
				complete = false
			}
		}
	}
	for path := range s.files {
		if !seen[path] {
			delete(s.files, path)
		}
	}
	scan := mergeSaved(s.files)
	scan.ran, scan.complete = true, complete
	return scan
}

// readSaved refreshes one file's cached data. A file that cannot be read or
// decoded (WoW may be writing it) keeps its last data and is read again on
// the next pass. game is the install's part of the game data, nil to leave
// the game data out; when it changes (the switch, the game's or the addon's
// version), the file is read again as when the file itself changed.
func (s *Service) readSaved(path string, game *gameInstall) bool {
	f := s.files[path]
	if f == nil {
		f = &savedFile{}
		s.files[path] = f
	}
	info, err := os.Stat(path)
	if err != nil {
		f.ok = false
		return false
	}
	if f.ok && f.size == info.Size() && f.modTime.Equal(info.ModTime()) && f.gameEnv == game.env() {
		return true
	}
	body, err := os.ReadFile(path)
	var d savedData
	if err == nil {
		d, err = decodeSaved(body)
	}
	if err != nil {
		f.ok = false
		if sig := fmt.Sprintf("%d/%d", info.Size(), info.ModTime().UnixNano()); f.failed != sig {
			f.failed = sig
			s.cfg.Logger.Warn("read addon SavedVariables; retrying on the next sync", "path", path, "err", err)
		}
		return false
	}
	gameBuckets := s.readGameData(path, d.gameData, game, f.game)
	*f = savedFile{size: info.Size(), modTime: info.ModTime(), awards: d.awards, raidEdits: d.raidEdits, signups: d.signups, orders: d.orders,
		kills: d.kills, guild: d.guild, game: gameBuckets, gameEnv: game.env(), ok: true}
	s.cfg.Logger.Info("read addon SavedVariables", "path", path, "awards", len(d.awards), "raid_edits", len(d.raidEdits),
		"signups", len(d.signups), "orders", len(d.orders), "kills", len(d.kills), "roster", len(d.guild.Roster), "bank_log", len(d.guild.BankLog),
		"bank", d.guild.Bank != nil, "calendar", d.guild.Calendar != nil, "game_buckets", len(gameBuckets))
	return true
}

func (s *Service) loadSent() map[string]string {
	if s.sent == nil {
		if s.cfg.Ledger != nil {
			s.sent = s.cfg.Ledger.Load(s.cfg.Server)
		}
		if s.sent == nil {
			s.sent = map[string]string{}
		}
	}
	return s.sent
}

func (s *Service) saveSent() {
	if s.cfg.Ledger == nil {
		return
	}
	if err := s.cfg.Ledger.Save(s.cfg.Server, s.sent); err != nil {
		s.cfg.Logger.Error("save the loot sync ledger", "err", err)
	}
}

func (s *Service) loadUploaded() Uploaded {
	if s.uploaded == nil {
		var up Uploaded
		if s.cfg.Ledger != nil {
			up = s.cfg.Ledger.LoadUploaded(s.cfg.Server)
		}
		s.uploaded = &up
	}
	return *s.uploaded
}

// noteUploaded moves the upload times forward (docs/cr-guild-sync.md,
// "uploaded"). For each switched-on part it takes the newest modification
// time of a SavedVariables file, read as it is now, that holds entries of the
// part and whose entries all have a final answer from the site in the ledger;
// a time never goes back. A file with no entries of a part does not count for
// it. It reports whether a time changed.
func (s *Service) noteUploaded(f Features, scan savedScan) bool {
	if !scan.ran {
		return false
	}
	sent := s.loadSent()
	old := s.loadUploaded()
	up := old
	for _, file := range s.files {
		if !file.ok {
			continue // its data is not the file as it is now
		}
		at := file.modTime.Unix()
		if f.Loot && at > up.Awards && awardsAnswered(file.awards, scan, sent) {
			up.Awards = at
		}
		if f.Roster && at > up.Roster && rosterAnswered(file.guild.Roster, scan, sent) {
			up.Roster = at
		}
		if f.Bank && at > up.Bank && bankAnswered(file.guild, scan, sent) {
			up.Bank = at
		}
		if f.Calendar && at > up.Calendar && calendarAnswered(file.guild.Calendar, sent) {
			up.Calendar = at
		}
		// Raids only once the sync answer shows the edits: the addon drops an
		// edit it holds as pending when uploaded.raids reaches its Changed.
		if f.Loot && !s.raidsStale && at > up.Raids && raidEditsAnswered(file.raidEdits, scan, sent) {
			up.Raids = at
		}
		// Signups likewise: the addon drops a signup it keeps when
		// uploaded.signups reaches its Changed, and then shows the raid's
		// signups and reserves from the file alone.
		if f.Loot && !s.raidsStale && at > up.Signups && signupsAnswered(file.signups, scan, sent) {
			up.Signups = at
		}
		// Orders likewise: the addon drops an order record when uploaded.orders
		// reaches its Changed, and by then the sync answer shows the order.
		if f.Loot && !s.raidsStale && at > up.Orders && ordersAnswered(file.orders, scan, sent) {
			up.Orders = at
		}
		// Kills likewise: once uploaded.kills reaches the time the game saved a
		// kill, the site has that version of it and the raids' loot lists in
		// the same file already leave its boss off where the lockout says so.
		if f.Loot && !s.raidsStale && at > up.Kills && killsAnswered(file.kills, scan, sent) {
			up.Kills = at
		}
	}
	if up == old {
		return false
	}
	s.uploaded = &up
	s.cfg.Logger.Info("guild sync upload times", "awards", up.Awards, "roster", up.Roster, "bank", up.Bank, "calendar", up.Calendar,
		"raids", up.Raids, "signups", up.Signups, "orders", up.Orders, "kills", up.Kills)
	if s.cfg.Ledger != nil {
		if err := s.cfg.Ledger.SaveUploaded(s.cfg.Server, up); err != nil {
			s.cfg.Logger.Error("save the guild sync upload times", "err", err)
		}
	}
	return true
}

// The *Answered helpers report whether a file holds entries of a part and the
// site has a final answer for every one. An entry counts as answered when the
// ledger holds the version the scan merged for its uid, which is the file's
// own or a newer one from another file.

func awardsAnswered(awards []Award, scan savedScan, sent map[string]string) bool {
	for _, a := range awards {
		if sent[a.UID] != scan.awards[a.UID].Fingerprint() {
			return false
		}
	}
	return len(awards) > 0
}

func rosterAnswered(roster []RosterEvent, scan savedScan, sent map[string]string) bool {
	for _, e := range roster {
		if sent[rosterKeyPrefix+e.UID] != scan.roster[e.UID].Fingerprint() {
			return false
		}
	}
	return len(roster) > 0
}

// bankAnswered counts the bank snapshot (answered once the site took one of
// its guild at least as new) and the log entries.
func bankAnswered(g GuildData, scan savedScan, sent map[string]string) bool {
	if g.Bank != nil {
		at, ok := sent[bankKeyPrefix+g.Bank.Guild]
		if !ok || g.Bank.At > ledgerAt(at) {
			return false
		}
	}
	for _, e := range g.BankLog {
		if sent[bankLogKeyPrefix+e.UID] != scan.bankLog[e.UID].Fingerprint() {
			return false
		}
	}
	return g.Bank != nil || len(g.BankLog) > 0
}

// calendarAnswered: the site took a calendar of its guild at least as new.
func calendarAnswered(c *CalendarSnapshot, sent map[string]string) bool {
	if c == nil {
		return false
	}
	at, ok := sent[calendarKeyPrefix+c.Guild]
	return ok && c.At <= ledgerAt(at)
}

// syncAwards uploads the awards whose uid is new or whose fingerprint differs
// from the version the site last answered for.
func (s *Service) syncAwards(ctx context.Context, c *api, scan savedScan, pr *passResult) error {
	awards := scan.awards
	sent := s.loadSent()
	dirty := false
	if scan.complete { // forget uids no file has any more
		for uid := range sent {
			if strings.HasPrefix(uid, guildKeyPrefix) || strings.HasPrefix(uid, raidEditKeyPrefix) ||
				strings.HasPrefix(uid, signupKeyPrefix) || strings.HasPrefix(uid, orderKeyPrefix) || strings.HasPrefix(uid, killKeyPrefix) ||
				strings.HasPrefix(uid, gameDataKeyPrefix) {
				continue // not an award's: the other parts forget their own
			}
			if _, ok := awards[uid]; !ok {
				delete(sent, uid)
				dirty = true
			}
		}
	}
	var pending []Award
	for uid, a := range awards {
		if sent[uid] != a.Fingerprint() {
			pending = append(pending, a)
		}
	}
	sort.Slice(pending, func(i, j int) bool {
		if pending[i].At != pending[j].At {
			return pending[i].At < pending[j].At
		}
		return pending[i].UID < pending[j].UID
	})

	var err error
	uploaded, rejected, reason := 0, 0, ""
	for len(pending) > 0 {
		batch := pending[:min(len(pending), MaxAwardsPerRequest)]
		pending = pending[len(batch):]
		var results []Result
		if results, err = c.postAwards(ctx, batch); err != nil {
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
		for _, a := range batch {
			r, ok := byUID[a.UID]
			if !ok || !r.Final() {
				continue // no final answer: send again on the next pass
			}
			sent[a.UID] = a.Fingerprint()
			dirty = true
			if r.Status == "rejected" {
				rejected++
				if reason == "" {
					reason = r.Error
				}
				s.cfg.Logger.Warn("loot award rejected", "uid", a.UID, "item", a.Item, "name", a.Name, "raid", a.Raid, "error", r.Error)
			} else {
				uploaded++
			}
		}
		s.saveSent()
		dirty = false
	}
	if dirty {
		s.saveSent()
	}
	if uploaded > 0 {
		pr.moved(FeatureLoot, uploaded, NoteAwardsUploaded)
		s.cfg.Logger.Info("uploaded loot awards", "accepted", uploaded, "rejected", rejected)
		if !s.notifiedUpload {
			s.notifiedUpload = true
			s.cfg.Notify(Notice{Kind: NoticeAwardsUploaded, Count: uploaded})
		}
	}
	if rejected > 0 {
		s.cfg.Notify(Notice{Kind: NoticeAwardsRejected, Count: rejected, Detail: reason})
	}
	return err
}

// ledgerEntry is one roster event or bank log entry of an upload.
type ledgerEntry struct{ uid, key, fp string }

// syncGuild uploads the roster changes, bank and calendar of the switched-on
// features. It returns only 401 and 403, which end the pass; any other
// failure is the feature's error.
func (s *Service) syncGuild(ctx context.Context, c *api, f Features, scan savedScan, pr *passResult) error {
	if !scan.ran {
		return nil
	}
	sent := s.loadSent()
	if scan.complete && forgetGuildEntries(sent, scan) {
		s.saveSent()
	}
	if f.Roster {
		if err := s.syncRoster(ctx, c, scan, sent, pr); err != nil {
			return err
		}
	}
	if f.Bank {
		if err := s.syncBank(ctx, c, scan, sent, pr); err != nil {
			return err
		}
	}
	if f.Calendar {
		if err := s.syncCalendar(ctx, c, scan, sent, pr); err != nil {
			return err
		}
	}
	return nil
}

// forgetGuildEntries drops the roster events and bank log entries no file has
// any more (the addon keeps them 60 days).
func forgetGuildEntries(sent map[string]string, scan savedScan) bool {
	dirty := false
	for key := range sent {
		var ok bool
		switch {
		case strings.HasPrefix(key, rosterKeyPrefix):
			_, ok = scan.roster[strings.TrimPrefix(key, rosterKeyPrefix)]
		case strings.HasPrefix(key, bankLogKeyPrefix):
			_, ok = scan.bankLog[strings.TrimPrefix(key, bankLogKeyPrefix)]
		default:
			continue
		}
		if !ok {
			delete(sent, key)
			dirty = true
		}
	}
	return dirty
}

// skipGuild reports whether a guild's data cannot go up now: no guild known,
// or one the site refused.
func (s *Service) skipGuild(feature, guild string, entries int, pr *passResult) bool {
	if guild == "" {
		s.cfg.Logger.Debug("guild data without a guild name; not uploaded", "feature", feature, "entries", entries)
		return true
	}
	if s.wrongGuild[guild] {
		pr.fail(feature, ReasonWrongGuild+":"+guild)
		return true
	}
	return false
}

// guildError files a failed guild upload under its feature. It returns the
// error only for 401 and 403.
func (s *Service) guildError(feature, guild string, err error, pr *passResult) error {
	if authError(err) {
		return err
	}
	if errWrongGuild(err) {
		s.cfg.Logger.Warn("the site refuses data of this guild; not sending it again until the next sign-in or start",
			"feature", feature, "guild", guild)
		if s.wrongGuild == nil {
			s.wrongGuild = map[string]bool{}
		}
		if !s.wrongGuild[guild] {
			s.wrongGuild[guild] = true
			s.cfg.Notify(Notice{Kind: NoticeWrongGuild, Detail: guild})
		}
		pr.fail(feature, ReasonWrongGuild+":"+guild)
		return nil
	}
	s.cfg.Logger.Warn("guild upload", "feature", feature, "guild", guild, "err", err)
	pr.fail(feature, s.reason(err))
	return nil
}

// record files the site's answers for a batch: final ones go into the
// ledger. It returns how many the site took (rejected ones are not counted).
func (s *Service) record(sent map[string]string, batch []ledgerEntry, results []Result, what string) int {
	byUID := make(map[string]Result, len(results))
	for i, r := range results {
		if r.UID == "" && i < len(batch) {
			r.UID = batch[i].uid // results are in order
		}
		byUID[r.UID] = r
	}
	taken := 0
	for _, e := range batch {
		r, ok := byUID[e.uid]
		if !ok || !guildFinal(r.Status) {
			continue // no final answer: send again on the next pass
		}
		sent[e.key] = e.fp
		if r.Status == "rejected" {
			s.cfg.Logger.Warn(what+" rejected", "uid", e.uid, "error", r.Error)
			continue
		}
		taken++
	}
	s.saveSent()
	return taken
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func ledgerAt(v string) int64 {
	n, _ := strconv.ParseInt(v, 10, 64)
	return n
}

// syncRoster uploads the roster events that are new or changed, per guild.
func (s *Service) syncRoster(ctx context.Context, c *api, scan savedScan, sent map[string]string, pr *passResult) error {
	byGuild := map[string][]RosterEvent{}
	for uid, e := range scan.roster {
		if sent[rosterKeyPrefix+uid] != e.Fingerprint() {
			byGuild[e.Guild] = append(byGuild[e.Guild], e)
		}
	}
	taken, tried := 0, false
	for _, guild := range sortedKeys(byGuild) {
		pending := byGuild[guild]
		if s.skipGuild(FeatureRoster, guild, len(pending), pr) {
			continue
		}
		sort.Slice(pending, func(i, j int) bool {
			if pending[i].At != pending[j].At {
				return pending[i].At < pending[j].At
			}
			return pending[i].UID < pending[j].UID
		})
		for len(pending) > 0 {
			batch := pending[:min(len(pending), MaxGuildEntriesPerRequest)]
			pending = pending[len(batch):]
			results, err := c.postRoster(ctx, rosterRequest{Guild: guild, Events: batch})
			if err != nil {
				if err := s.guildError(FeatureRoster, guild, err, pr); err != nil {
					return err
				}
				break
			}
			pr.ok(FeatureRoster)
			tried = true
			entries := make([]ledgerEntry, len(batch))
			for i, e := range batch {
				entries[i] = ledgerEntry{uid: e.UID, key: rosterKeyPrefix + e.UID, fp: e.Fingerprint()}
			}
			taken += s.record(sent, entries, results, "guild roster event")
		}
	}
	if tried {
		pr.moved(FeatureRoster, taken, NoteRosterUploaded)
		s.cfg.Logger.Info("uploaded guild roster changes", "accepted", taken)
	}
	return nil
}

// syncBank uploads, per guild, the bank snapshot when it is newer than the
// last one sent, and the log entries that are new or changed.
func (s *Service) syncBank(ctx context.Context, c *api, scan savedScan, sent map[string]string, pr *passResult) error {
	logs := map[string][]BankLogEntry{}
	for uid, e := range scan.bankLog {
		if sent[bankLogKeyPrefix+uid] != e.Fingerprint() {
			logs[e.Guild] = append(logs[e.Guild], e)
		}
	}
	guilds := map[string]bool{}
	for guild, snap := range scan.banks {
		if snap.At > ledgerAt(sent[bankKeyPrefix+guild]) {
			guilds[guild] = true
		}
	}
	for guild := range logs {
		guilds[guild] = true
	}
	taken, tried, stale := 0, false, false
	for _, guild := range sortedKeys(guilds) {
		snap, pending := scan.banks[guild], logs[guild]
		sendTabs := snap != nil && snap.At > ledgerAt(sent[bankKeyPrefix+guild])
		if s.skipGuild(FeatureBank, guild, len(pending), pr) {
			continue
		}
		sort.Slice(pending, func(i, j int) bool {
			if pending[i].At != pending[j].At {
				return pending[i].At < pending[j].At
			}
			return pending[i].UID < pending[j].UID
		})
		var at int64
		if snap != nil {
			at = snap.At
		}
		// The first request carries the tabs and money; further ones only
		// log entries (no tabs, money unknown), so they change no tab.
		for first := true; first || len(pending) > 0; first = false {
			batch := pending[:min(len(pending), MaxGuildEntriesPerRequest)]
			pending = pending[len(batch):]
			req := bankRequest{Guild: guild, At: at, Money: -1, Tabs: []BankTab{}, Log: append([]BankLogEntry{}, batch...)}
			withTabs := first && sendTabs
			if withTabs {
				req.Money, req.Tabs = snap.Money, append([]BankTab{}, snap.Tabs...)
				for i := range req.Tabs {
					if req.Tabs[i].Items == nil {
						req.Tabs[i].Items = []BankItem{}
					}
				}
			}
			ans, err := c.postBank(ctx, req)
			if err != nil {
				if err := s.guildError(FeatureBank, guild, err, pr); err != nil {
					return err
				}
				break
			}
			pr.ok(FeatureBank)
			tried = true
			if withTabs {
				sent[bankKeyPrefix+guild] = strconv.FormatInt(snap.At, 10)
				if ans.Tabs == "stale" {
					stale = true
				} else {
					taken += len(req.Tabs)
				}
			}
			entries := make([]ledgerEntry, len(batch))
			for i, e := range batch {
				entries[i] = ledgerEntry{uid: e.UID, key: bankLogKeyPrefix + e.UID, fp: e.Fingerprint()}
			}
			taken += s.record(sent, entries, ans.Results, "guild bank log entry")
		}
	}
	if tried {
		note := NoteBankUploaded
		if stale {
			note = NoteBankStale
		}
		pr.moved(FeatureBank, taken, note)
		s.cfg.Logger.Info("uploaded the guild bank", "tabs_and_entries", taken, "stale", stale)
	}
	return nil
}

// syncCalendar uploads, per guild, the calendar read when it is newer than the
// last one sent.
func (s *Service) syncCalendar(ctx context.Context, c *api, scan savedScan, sent map[string]string, pr *passResult) error {
	for _, guild := range sortedKeys(scan.calendars) {
		cal := scan.calendars[guild]
		if cal.At <= ledgerAt(sent[calendarKeyPrefix+guild]) {
			continue
		}
		if s.skipGuild(FeatureCalendar, guild, len(cal.Events), pr) {
			continue
		}
		events := append([]CalendarEvent{}, cal.Events...)
		if len(events) > MaxGuildEntriesPerRequest {
			// A snapshot cannot be split: keep the soonest events.
			sort.SliceStable(events, func(i, j int) bool { return events[i].Starts < events[j].Starts })
			s.cfg.Logger.Warn("guild calendar has more events than one upload takes; sending the soonest",
				"events", len(events), "sent", MaxGuildEntriesPerRequest)
			events = events[:MaxGuildEntriesPerRequest]
		}
		ans, err := c.postCalendar(ctx, calendarRequest{Guild: guild, At: cal.At, From: cal.From, To: cal.To, Events: events})
		if err != nil {
			if err := s.guildError(FeatureCalendar, guild, err, pr); err != nil {
				return err
			}
			continue
		}
		pr.ok(FeatureCalendar)
		sent[calendarKeyPrefix+guild] = strconv.FormatInt(cal.At, 10)
		s.saveSent()
		note := NoteCalendarUploaded
		if ans.Status == "stale" {
			note = NoteCalendarStale
		}
		pr.moved(FeatureCalendar, len(events), note)
		s.cfg.Logger.Info("uploaded the guild calendar", "guild", guild, "events", len(events), "status", ans.Status)
	}
	return nil
}

// Connect runs the browser sign-in; open shows the approval page.
func (s *Service) Connect(ctx context.Context, open func(string)) {
	pairCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	if s.pairing {
		s.mu.Unlock()
		cancel()
		return
	}
	s.pairing, s.pairCancel, s.pairCode, s.pairMsg = true, cancel, "", ""
	s.mu.Unlock()
	s.publish()

	msg := s.pair(pairCtx, open)
	cancel()

	s.mu.Lock()
	s.pairing, s.pairCancel, s.pairCode, s.pairMsg = false, nil, "", msg
	s.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	s.publish()
	s.SyncNow()
}

// CancelConnect stops a sign-in that is waiting for approval.
func (s *Service) CancelConnect() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pairCancel != nil {
		s.pairCancel()
	}
}

// pair returns the outcome as a Reason*, or "" when connected.
func (s *Service) pair(ctx context.Context, open func(string)) string {
	host := s.Host()
	flow := &deviceFlow{base: s.cfg.Server, http: s.http, name: s.cfg.DeviceName}
	device, err := flow.start(ctx)
	if ctx.Err() != nil {
		return ReasonCanceled
	}
	if err != nil {
		s.cfg.Logger.Error("loot device authorization", "err", err)
		s.cfg.Notify(Notice{Kind: NoticeConnectFailed, Detail: host})
		return ReasonOffline
	}
	s.mu.Lock()
	s.pairCode = device.UserCode
	s.mu.Unlock()
	s.publish()
	if open != nil {
		open(VerificationURL(device))
	}

	outcome, creds, err := flow.wait(ctx, device)
	if outcome != Approved && ctx.Err() != nil {
		return ReasonCanceled
	}
	switch {
	case outcome == Approved && err == nil:
		if err := s.saveCredentials(creds); err != nil {
			s.cfg.Logger.Error("save loot sign-in", "err", err)
			s.cfg.Notify(Notice{Kind: NoticeKeychainFailed, Detail: "save"})
			return ReasonKeychain
		}
		s.cfg.Notify(Notice{Kind: NoticeConnected, Detail: creds.Name})
		return ""
	case err != nil:
		s.cfg.Logger.Warn("loot device authorization wait", "err", err)
		s.cfg.Notify(Notice{Kind: NoticeConnectFailed, Detail: host})
		return ReasonOffline
	case outcome == Denied:
		s.cfg.Notify(Notice{Kind: NoticeConnectDenied})
		return ReasonDenied
	default:
		s.cfg.Notify(Notice{Kind: NoticeConnectExpired})
		return ReasonExpired
	}
}

func (s *Service) saveCredentials(c *Credentials) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.Keychain.Save != nil {
		if err := s.cfg.Keychain.Save(string(raw)); err != nil {
			return err
		}
	}
	s.creds = c
	s.gen++
	s.state, s.name, s.guild, s.errMsg = StateConnected, c.Name, "", ""
	s.lastSync, s.raids, s.haveRaids = time.Time{}, 0, false
	s.resetFeatureStatus()
	return nil
}

// Disconnect revokes the token on the site (best effort) and forgets it.
func (s *Service) Disconnect(ctx context.Context) {
	s.mu.Lock()
	creds := s.creds
	s.mu.Unlock()
	if creds != nil {
		revokeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		if err := s.api(creds).revoke(revokeCtx); err != nil {
			s.cfg.Logger.Warn("revoke loot sign-in", "err", err)
		}
		cancel()
	}
	s.mu.Lock()
	if s.cfg.Keychain.Delete != nil {
		if err := s.cfg.Keychain.Delete(); err != nil {
			s.mu.Unlock()
			s.cfg.Logger.Error("delete loot sign-in", "err", err)
			s.cfg.Notify(Notice{Kind: NoticeKeychainFailed, Detail: "delete"})
			return
		}
	}
	s.creds = nil
	s.gen++
	s.pairMsg = ""
	s.resetFeatureStatus()
	s.mu.Unlock()
	s.publish()
}
