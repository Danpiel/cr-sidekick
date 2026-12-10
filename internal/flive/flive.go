// Package flive streams the combat log WoW is writing to a live report on Forever Logs, so a raid shows on the
// site while it happens.
//
// A live report opens once the newest log of a running WoW Forever client grows and holds a fight, and takes the
// new lines every few seconds until the game closes, a newer log takes over, live upload is turned off, or an hour
// passes without a fight. Each segment is a range of the log file; the range in flight is saved before it is sent,
// so a dropped connection or a restart of Sidekick resends the same bytes under the same number. A log that went
// live is covered by its report: Covered tells the upload at game exit not to make a second one.
package flive

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/flogs"
	"github.com/Danpiel/cr-sidekick/internal/watch"
)

const (
	pollEvery      = time.Second
	lookEvery      = 5 * time.Second // the client list and the game process
	flushAfter     = 5 * time.Second // new lines wait at most this long
	maxSegment     = 4 << 20         // raw bytes in one segment, as the site's Uploader sends
	maxScan        = 8 << 20         // bytes searched for a fight in one poll
	segmentsAtOnce = 4               // a long backlog is sent over several polls
	heartbeatEvery = 30 * time.Second
	idleAfter      = time.Hour       // no fight this long: the raid is over
	settleAfter    = 5 * time.Second // after the game closed, the log must stop growing this long
	retryMin       = 5 * time.Second
	retryMax       = time.Minute
	unavailableFor = 6 * time.Hour  // the site has no live upload: ask again this much later
	closeGiveUp    = 24 * time.Hour // a report that cannot be closed this long is given up
	keepFor        = 7 * 24 * time.Hour
	pruneEvery     = time.Hour
	coverWait      = 3 * time.Minute
)

// Session states.
const (
	stateLive    = "live"
	stateClosing = "closing" // the rest of the log is being sent, then the report is finalized
	stateDone    = "done"
	stateFailed  = "failed" // the site stopped taking it, or the log went away: the upload at exit sends the log
)

// Why a report closes.
const (
	reasonExit  = "exit"  // the game closed
	reasonNewer = "newer" // the game writes a newer log
	reasonOff   = "off"   // live upload was turned off, Chronicle was chosen, or the sign-in ended
	reasonIdle  = "idle"  // no fight for an hour
)

// API is the site's live upload; *flogs.Session is one.
type API interface {
	LiveStart(ctx context.Context, s flogs.LiveStart) (int64, error)
	LiveSegment(ctx context.Context, reportID, seq int64, gz []byte) error
	LiveHeartbeat(ctx context.Context, reportID int64) error
	LiveFinalize(ctx context.Context, reportID int64) error
	ReportURL(id int64) string
}

// Install is one WoW Forever client whose logs may go live.
type Install struct {
	Dir   string
	Globs []string // its combat log patterns
}

// Config wires the manager to Sidekick.
type Config struct {
	API       API
	StatePath string
	// Installs are the clients to follow now. It is empty while live upload is off, Forever Logs is not the site
	// logs go to, or nobody is signed in; a report whose client is not listed closes.
	Installs func() []Install
	Running  func(ctx context.Context, dir string) bool
	// Report describes the report a log opens.
	Report func(path string) flogs.LiveStart
	// OnChange is called when a report opens or closes.
	OnChange func()
	Notify   func(title, detail string)
	Logger   *slog.Logger
	Now      func() time.Time
}

type segment struct {
	Seq  int64 `json:"seq"`
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// session is one live report of one log file.
type session struct {
	ReportID int64  `json:"report_id"`
	URL      string `json:"url"`
	// Start is the file offset the report's stream begins at: 0, or where an earlier report of the same log ended.
	// A report that begins later gets the log's first line (COMBAT_LOG_VERSION, Header bytes) first.
	Start  int64    `json:"start"`
	Header int64    `json:"header,omitempty"`
	Acked  int64    `json:"acked"` // file offset the site has
	Seq    int64    `json:"seq"`   // the last segment the site took
	Next   *segment `json:"next,omitempty"`
	State  string   `json:"state"`
	Reason string   `json:"reason,omitempty"`
	// Combat is when the last fight line was sent, by this computer's clock.
	Combat  time.Time `json:"combat"`
	Started time.Time `json:"started"`
	Closed  time.Time `json:"closed,omitempty"` // when it began closing or failed
}

type logFile struct {
	Path     string     `json:"path"`
	Sessions []*session `json:"sessions"`
}

func (f *logFile) last() *session {
	if len(f.Sessions) == 0 {
		return nil
	}
	return f.Sessions[len(f.Sessions)-1]
}

// open is the report still taking this log, or nil.
func (f *logFile) open() *session {
	if s := f.last(); s != nil && (s.State == stateLive || s.State == stateClosing) {
		return s
	}
	return nil
}

type state struct {
	Files map[string]*logFile `json:"files"`
}

// follow is what one poll learns about a log file; it is not saved.
type follow struct {
	path    string
	dir     string // its client
	size    int64  // -1: not seen yet
	grew    bool   // grew while its game ran, since Sidekick started
	grewAt  time.Time
	scanned int64     // with no open report: how far the log was searched for a fight
	pending time.Time // when unsent lines were first seen
	retryAt time.Time
	backoff time.Duration
	beatAt  time.Time
}

// Manager runs the live reports.
type Manager struct {
	cfg Config

	// Run's own.
	st          state
	files       map[string]*follow
	installs    []Install
	listed      map[string]bool
	running     map[string]bool
	lookedAt    time.Time
	prunedAt    time.Time
	unavailable time.Time

	mu  sync.Mutex
	pub map[string][]session // a copy of the saved sessions for Covered and Active
}

// New reads the saved reports.
func New(cfg Config) *Manager {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	m := &Manager{cfg: cfg, files: map[string]*follow{}, listed: map[string]bool{}, running: map[string]bool{}}
	if raw, err := os.ReadFile(cfg.StatePath); err == nil {
		if err := json.Unmarshal(raw, &m.st); err != nil {
			cfg.Logger.Warn("read live reports", "err", err)
		}
	}
	if m.st.Files == nil {
		m.st.Files = map[string]*logFile{}
	}
	m.prune(cfg.Now())
	m.publish()
	return m
}

// Run polls until ctx ends. An open report stays open across a restart of Sidekick and is picked up again.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		m.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *Manager) tick(ctx context.Context) {
	now := m.cfg.Now()
	if now.Sub(m.lookedAt) >= lookEvery {
		m.look(ctx, now)
	}
	if now.Sub(m.prunedAt) >= pruneEvery {
		if m.prune(now) {
			m.save()
		}
	}

	// The log each running client writes now: the newest that grew since Sidekick started, or has a report open.
	want := map[string]*follow{}
	for _, in := range m.installs {
		var best *follow
		var bestAt time.Time
		for _, f := range watch.Files(in.Globs) {
			fl := m.follow(f.Path, in.Dir)
			if fl.size >= 0 && f.Size > fl.size {
				fl.grewAt = now
				if m.running[in.Dir] {
					fl.grew = true
				}
			}
			fl.size = f.Size
			if !m.running[in.Dir] {
				continue
			}
			if lf := m.st.Files[keyOf(f.Path)]; !fl.grew && (lf == nil || lf.open() == nil) {
				continue
			}
			if at := startedAt(f.Path); best == nil || at.After(bestAt) {
				best, bestAt = fl, at
			}
		}
		if best != nil {
			want[keyOf(best.path)] = best
		}
	}

	keys := make([]string, 0, len(m.st.Files))
	for key := range m.st.Files {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		lf := m.st.Files[key]
		s := lf.open()
		if s == nil {
			continue
		}
		fl := m.follow(lf.Path, "")
		if s.State == stateLive {
			switch {
			case want[key] == nil:
				m.close(fl, s, m.reason(fl), now)
			case !s.Combat.IsZero() && now.Sub(s.Combat) >= idleAfter:
				m.close(fl, s, reasonIdle, now)
			}
		}
		m.pump(ctx, fl, s, now)
	}

	for key, fl := range want {
		if lf := m.st.Files[key]; lf == nil || lf.open() == nil {
			m.start(ctx, key, fl, now)
		}
	}
}

// look reads the client list and which games run.
func (m *Manager) look(ctx context.Context, now time.Time) {
	m.lookedAt = now
	m.installs = m.cfg.Installs()
	m.listed = map[string]bool{}
	m.running = map[string]bool{}
	for _, in := range m.installs {
		m.listed[in.Dir] = true
		m.running[in.Dir] = m.cfg.Running(ctx, in.Dir)
	}
}

func (m *Manager) follow(path, dir string) *follow {
	key := keyOf(path)
	fl := m.files[key]
	if fl == nil {
		fl = &follow{path: path, size: -1}
		m.files[key] = fl
	}
	if dir != "" {
		fl.dir = dir
	}
	return fl
}

// reason is why a live report whose log is no longer wanted closes.
func (m *Manager) reason(fl *follow) string {
	switch {
	case fl.dir == "" || !m.listed[fl.dir]:
		return reasonOff
	case !m.running[fl.dir]:
		return reasonExit
	}
	return reasonNewer
}

func (m *Manager) close(fl *follow, s *session, reason string, now time.Time) {
	s.State, s.Reason, s.Closed = stateClosing, reason, now
	fl.retryAt, fl.backoff = time.Time{}, 0
	m.cfg.Logger.Info("closing live report", "id", s.ReportID, "reason", reason, "file", fl.path)
	m.save()
}

// start opens a report for a log once the unsent part holds a fight.
func (m *Manager) start(ctx context.Context, key string, fl *follow, now time.Time) {
	if now.Before(m.unavailable) || now.Before(fl.retryAt) {
		return
	}
	var from int64
	if lf := m.st.Files[key]; lf != nil {
		if last := lf.last(); last != nil {
			if last.State == stateFailed {
				return // the upload at exit sends this log
			}
			from = last.Acked
		}
	}
	fl.scanned = max(fl.scanned, from)
	if fl.size <= fl.scanned {
		return
	}
	found, upTo, err := scanCombat(fl.path, fl.scanned, fl.size)
	if err != nil {
		return
	}
	if !found {
		fl.scanned = upTo
		return
	}
	id, err := m.cfg.API.LiveStart(ctx, m.cfg.Report(fl.path))
	switch {
	case errors.Is(err, flogs.ErrLiveUnavailable) || (err != nil && !temporary(err)):
		m.unavailable = now.Add(unavailableFor)
		m.cfg.Logger.Warn("forever logs takes no live report now", "err", err, "ask again", m.unavailable)
		return
	case err != nil:
		m.retry(fl, now, "open a live report", err)
		return
	}
	s := &session{
		ReportID: id, URL: m.cfg.API.ReportURL(id), Start: from, Acked: from, State: stateLive,
		Started: now, Combat: now,
	}
	if from > 0 {
		s.Header = headerEnd(fl.path)
	}
	lf := m.st.Files[key]
	if lf == nil {
		lf = &logFile{Path: fl.path}
		m.st.Files[key] = lf
	}
	lf.Sessions = append(lf.Sessions, s)
	fl.pending = now.Add(-flushAfter) // send what is there right away
	fl.backoff, fl.beatAt = 0, now
	m.cfg.Logger.Info("live report started", "id", id, "url", s.URL, "file", fl.path, "from", from)
	m.save()
	m.changed()
	if m.cfg.Notify != nil {
		m.cfg.Notify(flogs.Name, "Your fights are live on Forever Logs. Open the report from Sidekick.")
	}
}

// pump sends the new lines of an open report, keeps it alive and finalizes it once it is closing and all is sent.
func (m *Manager) pump(ctx context.Context, fl *follow, s *session, now time.Time) {
	if now.Before(fl.retryAt) {
		return
	}
	if s.State == stateClosing && now.Sub(s.Closed) >= closeGiveUp {
		m.fail(ctx, s, errors.New("the live report could not be closed for a day"), now)
		return
	}
	if s.Next != nil && !m.send(ctx, fl, s, *s.Next, nil, now) {
		return
	}
	size, err := sizeOf(fl.path)
	if err != nil || size < s.Acked {
		if err == nil {
			err = errors.New("the log got shorter")
		}
		m.fail(ctx, s, err, now)
		return
	}
	// At game exit the last line goes too, cut or not, once the log has settled.
	final := s.State == stateClosing && s.Reason == reasonExit
	if final && now.Sub(fl.grewAt) < settleAfter {
		return
	}
	drained := size == s.Acked
	if !drained {
		if fl.pending.IsZero() {
			fl.pending = now
		}
		due := s.State == stateClosing || now.Sub(fl.pending) >= flushAfter || size-s.Acked >= maxSegment
		sent := false
		for n := 0; due && n < segmentsAtOnce && size > s.Acked; n++ {
			seg, data, ok, err := m.cut(fl, s, size, final)
			if err != nil {
				m.fail(ctx, s, err, now)
				return
			}
			if !ok {
				drained = s.State == stateClosing // only a cut line is left, and it stays out
				break
			}
			s.Next = &seg
			m.save()
			if !m.send(ctx, fl, s, seg, data, now) {
				return
			}
			sent = true
		}
		if sent {
			fl.pending = time.Time{}
		}
		drained = drained || size == s.Acked
	}
	switch {
	case s.State == stateClosing && drained:
		m.finalize(ctx, fl, s, now)
	case s.State == stateLive && now.Sub(fl.beatAt) >= heartbeatEvery:
		fl.beatAt = now
		if err := m.cfg.API.LiveHeartbeat(ctx, s.ReportID); err != nil {
			m.cfg.Logger.Debug("live report heartbeat", "id", s.ReportID, "err", err)
		}
	}
}

// cut takes the next segment from the log: whole lines up to maxSegment, or all that is left when final.
func (m *Manager) cut(fl *follow, s *session, size int64, final bool) (segment, []byte, bool, error) {
	end := min(size, s.Acked+maxSegment)
	data, err := readRange(fl.path, s.Acked, end)
	if err != nil {
		return segment{}, nil, false, err
	}
	n := bytes.LastIndexByte(data, '\n') + 1
	if (final && end == size) || (n == 0 && len(data) == maxSegment) {
		n = len(data)
	}
	if n == 0 {
		return segment{}, nil, false, nil
	}
	data = data[:n]
	if hasCombat(data) {
		s.Combat = m.cfg.Now()
	}
	return segment{Seq: s.Seq + 1, From: s.Acked, To: s.Acked + int64(n)}, data, true, nil
}

// send delivers one segment; data is its bytes, nil to read them again. It reports whether the site took it.
func (m *Manager) send(ctx context.Context, fl *follow, s *session, seg segment, data []byte, now time.Time) bool {
	if data == nil {
		var err error
		if data, err = readRange(fl.path, seg.From, seg.To); err != nil {
			m.fail(ctx, s, err, now)
			return false
		}
	}
	if seg.Seq == 1 && s.Header > 0 {
		head, err := readRange(fl.path, 0, s.Header)
		if err != nil {
			m.fail(ctx, s, err, now)
			return false
		}
		data = append(head, data...)
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	gz, err := gzipBytes(data)
	if err != nil {
		m.fail(ctx, s, err, now)
		return false
	}
	err = m.cfg.API.LiveSegment(ctx, s.ReportID, seg.Seq, gz)
	switch {
	case err == nil:
		s.Seq, s.Acked, s.Next = seg.Seq, seg.To, nil
		fl.backoff = 0
		m.save()
		return true
	case ctx.Err() != nil:
		return false
	case errors.Is(err, flogs.ErrLiveClosed), errors.Is(err, flogs.ErrLiveUnavailable), !temporary(err):
		m.fail(ctx, s, err, now)
		return false
	}
	m.retry(fl, now, "send live segment", err)
	return false
}

// temporary reports whether a failed call may pass later: the network or the site is down, or the sign-in is being
// renewed. Any other refusal is final.
func temporary(err error) bool {
	return errors.Is(err, flogs.ErrUnauthorized) || flogs.Retryable(err)
}

func (m *Manager) finalize(ctx context.Context, fl *follow, s *session, now time.Time) {
	err := m.cfg.API.LiveFinalize(ctx, s.ReportID)
	switch {
	case err == nil:
		s.State = stateDone
		m.cfg.Logger.Info("live report closed", "id", s.ReportID, "url", s.URL, "reason", s.Reason, "bytes", s.Acked-s.Start)
		m.save()
		m.changed()
	case ctx.Err() != nil:
	case errors.Is(err, flogs.ErrLiveUnavailable) || !temporary(err) || now.Sub(s.Closed) >= closeGiveUp:
		m.fail(ctx, s, err, now)
	default:
		m.retry(fl, now, "close live report", err)
	}
}

// fail gives a report up: the upload at game exit sends the log instead.
func (m *Manager) fail(ctx context.Context, s *session, err error, now time.Time) {
	s.State, s.Next, s.Closed = stateFailed, nil, now
	s.Reason = err.Error()
	m.cfg.Logger.Warn("live report stopped; the log uploads when the game closes", "id", s.ReportID, "err", err)
	if !errors.Is(err, flogs.ErrLiveClosed) && !errors.Is(err, flogs.ErrLiveUnavailable) {
		_ = m.cfg.API.LiveFinalize(ctx, s.ReportID) // keep what the site has
	}
	m.save()
	m.changed()
	if m.cfg.Notify != nil {
		m.cfg.Notify(flogs.Name, "The live report stopped. The log will upload when the game closes.")
	}
}

func (m *Manager) retry(fl *follow, now time.Time, what string, err error) {
	fl.backoff = min(max(fl.backoff*2, retryMin), retryMax)
	fl.retryAt = now.Add(fl.backoff)
	m.cfg.Logger.Warn("live upload: "+what+", will retry", "err", err, "in", fl.backoff)
}

func (m *Manager) changed() {
	if m.cfg.OnChange != nil {
		m.cfg.OnChange()
	}
}

// prune forgets reports that ended a week ago.
func (m *Manager) prune(now time.Time) bool {
	m.prunedAt = now
	changed := false
	for key, lf := range m.st.Files {
		kept := lf.Sessions[:0]
		for _, s := range lf.Sessions {
			if (s.State == stateDone || s.State == stateFailed) && now.Sub(s.Closed) > keepFor {
				changed = true
				continue
			}
			kept = append(kept, s)
		}
		lf.Sessions = kept
		if len(kept) == 0 {
			delete(m.st.Files, key)
			changed = true
		}
	}
	return changed
}

// save writes the reports (a temporary file renamed over the old one) and publishes them.
func (m *Manager) save() {
	m.publish()
	raw, err := json.MarshalIndent(m.st, "", "  ")
	if err != nil {
		return
	}
	if err := writeFile(m.cfg.StatePath, raw); err != nil {
		m.cfg.Logger.Warn("save live reports", "err", err)
	}
}

func (m *Manager) publish() {
	pub := make(map[string][]session, len(m.st.Files))
	for key, lf := range m.st.Files {
		list := make([]session, len(lf.Sessions))
		for i, s := range lf.Sessions {
			list[i] = *s
			list[i].Next = nil
		}
		pub[key] = list
	}
	m.mu.Lock()
	m.pub = pub
	m.mu.Unlock()
}

func (m *Manager) view(key string) []session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pub[key]
}

// Active is the page of the report that is live now, or "".
func (m *Manager) Active() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	url, at := "", time.Time{}
	for _, list := range m.pub {
		if len(list) == 0 {
			continue
		}
		if s := list[len(list)-1]; s.State == stateLive && s.Started.After(at) {
			url, at = s.URL, s.Started
		}
	}
	return url
}

// Covered tells the upload of a log's first size bytes whether a live report already has them, and its page. A
// report still being closed is waited for; one that failed, or a fight after the last report, is not covered.
func (m *Manager) Covered(ctx context.Context, path string, size int64) (string, bool) {
	key := keyOf(path)
	deadline := time.Now().Add(coverWait)
	for {
		list := m.view(key)
		if len(list) == 0 {
			return "", false
		}
		for _, s := range list {
			if s.State == stateFailed {
				return "", false
			}
		}
		last := list[len(list)-1]
		switch last.State {
		case stateLive:
			return last.URL, true // an upload while the game runs: the live report is the one to open
		case stateDone:
			if last.Acked >= size {
				return last.URL, true
			}
			// What came after an idle close is covered if it holds no fight.
			if found, err := fightIn(path, last.Acked, size); err == nil && !found {
				return last.URL, true
			}
			return "", false
		}
		if time.Now().After(deadline) {
			return "", false
		}
		select {
		case <-ctx.Done():
			return "", false
		case <-time.After(time.Second):
		}
	}
}

// fightIn reports whether bytes [from, to) of the log hold a fight, a last line without its newline included.
func fightIn(path string, from, to int64) (bool, error) {
	for from < to {
		found, upTo, err := scanCombat(path, from, to)
		if err != nil || found {
			return found, err
		}
		if upTo == from {
			data, err := readRange(path, from, to)
			if err != nil {
				return false, err
			}
			return isCombat(data), nil
		}
		from = upTo
	}
	return false, nil
}

// combatEvents are the event types that mean a fight is going on: the list the site's Uploader keys its pulls on.
var combatEvents = map[string]bool{
	"SWING_DAMAGE": true, "SWING_MISSED": true,
	"SPELL_DAMAGE": true, "SPELL_MISSED": true,
	"SPELL_PERIODIC_DAMAGE": true, "SPELL_PERIODIC_MISSED": true,
	"RANGE_DAMAGE": true, "RANGE_MISSED": true,
	"DAMAGE_SHIELD": true, "DAMAGE_SHIELD_MISSED": true, "DAMAGE_SPLIT": true,
}

// isCombat reads "12/10/2026 20:58:25.9912  SPELL_DAMAGE,…": the event after the two spaces.
func isCombat(line []byte) bool {
	if len(line) == 0 || line[0] < '0' || line[0] > '9' {
		return false
	}
	i := bytes.Index(line, []byte("  "))
	if i < 0 || i > 40 {
		return false
	}
	rest := line[i+2:]
	j := bytes.IndexByte(rest, ',')
	if j <= 0 || j > 40 {
		return false
	}
	return combatEvents[string(rest[:j])]
}

func hasCombat(data []byte) bool {
	for len(data) > 0 {
		line := data
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			line, data = data[:i], data[i+1:]
		} else {
			data = nil
		}
		if isCombat(line) {
			return true
		}
	}
	return false
}

// scanCombat searches whole lines of the log from offset from (at most maxScan bytes, before to) for a fight. upTo
// is where the search stopped: the end of the last whole line read.
func scanCombat(path string, from, to int64) (found bool, upTo int64, err error) {
	end := min(to, from+maxScan)
	data, err := readRange(path, from, end)
	if err != nil {
		return false, from, err
	}
	n := bytes.LastIndexByte(data, '\n') + 1
	if n == 0 && len(data) == maxScan {
		n = len(data)
	}
	return hasCombat(data[:n]), from + int64(n), nil
}

// headerEnd is the length of the log's first line when it is the COMBAT_LOG_VERSION header, else 0.
func headerEnd(path string) int64 {
	data, err := readRange(path, 0, 4096)
	if err != nil {
		return 0
	}
	i := bytes.IndexByte(data, '\n')
	if i < 0 || !bytes.Contains(data[:i], []byte("COMBAT_LOG_VERSION")) {
		return 0
	}
	return int64(i + 1)
}

// clientLogName is the name WoW gives a combat log: WoWCombatLog-MMDDYY_HHMMSS.txt.
var clientLogName = regexp.MustCompile(`^WoWCombatLog-(\d{6}_\d{6})\.txt$`)

// startedAt orders logs: by the time in the name, else by the last change.
func startedAt(path string) time.Time {
	if m := clientLogName.FindStringSubmatch(filepath.Base(path)); m != nil {
		if t, err := time.ParseInLocation("010206_150405", m[1], time.Local); err == nil {
			return t
		}
	}
	if fi, err := os.Stat(path); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
}

func keyOf(path string) string {
	p := filepath.Clean(path)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		p = strings.ToLower(p)
	}
	return p
}

// sizeOf reads the size through an open handle: on Windows the directory entry lags while the game appends.
func sizeOf(path string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

// readRange reads bytes [from, to) of the file, fewer if it is shorter.
func readRange(path string, from, to int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if to <= from {
		return nil, nil
	}
	buf := make([]byte, to-from)
	n, err := f.ReadAt(buf, from)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf[:n], nil
}

func gzipBytes(data []byte) ([]byte, error) {
	var b bytes.Buffer
	zw, err := gzip.NewWriterLevel(&b, gzip.BestSpeed) // the game is running: spend little CPU
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(data); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func writeFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
