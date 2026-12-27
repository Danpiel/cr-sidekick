// Package wcl sends WoW Forever combat logs to Warcraft Logs through the Archon App (internal/archon): live while
// the game runs, or each finished log after the game closes.
//
// Archon takes a command only on the launch that starts it, and runs one operation at a time. So the manager
// starts Archon itself, one operation per launch, follows it in Archon's log, and closes the Archon it started
// when the operation is over. An Archon the user opened is never closed by the manager: it waits and says so.
//
// While the site is switched off the manager does not touch Archon at all, and it starts Archon by itself only when
// Archon's log shows that somebody is signed in there: until then the window asks the user to open it and sign in.
package wcl

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/archon"
	"github.com/Danpiel/cr-sidekick/internal/legacy"
)

// Name is the site's name in messages.
const Name = "Warcraft Logs"

// Mode is when a log goes to the site.
type Mode string

// The modes.
const (
	// ModeLive: a live report during the game; a log the live report did not cover is uploaded after the game.
	ModeLive Mode = "live"
	// ModeAfter: each log is uploaded once, after the game closes.
	ModeAfter Mode = "after"
)

// State is what the manager is doing.
type State int

// The manager's states.
const (
	Off       State = iota // switched off
	NoApp                  // the Archon App is not installed
	Ready                  // nothing to send
	Blocked                // there is work, but an Archon the user opened is running and takes no command
	Starting               // Archon was started and has not begun the operation yet
	SignIn                 // nobody is signed in in Archon, so it is not started; or it was and waits for the sign-in
	Uploading              // a finished log is going up
	Live                   // a live report is running
	Done                   // the last log is on the site
	Failed                 // the last operation failed
)

// Status is the manager's state for the window.
type Status struct {
	State     State
	Detail    string    // an English sentence; "" when the state says it all
	ReportURL string    // the running live report, else the last report
	At        time.Time // when that report was made
	Queued    int       // logs waiting for upload
	File      string    // the log in hand, its file name
	AppOpen   bool      // an Archon App is running
}

// Install is a WoW Forever client whose logs go to the site.
type Install struct {
	Dir   string
	Globs []string // its combat logs
}

// App is the Archon App as the manager uses it.
type App interface {
	Find() (exe string, ok bool)
	Running(ctx context.Context) ([]int32, error)
	Start(exe string, args []string) error
	Stop(pids []int32, force bool)
	LogEnd() archon.Mark
	LogRead(from archon.Mark) ([]archon.Event, archon.Mark)
}

// Config wires the manager.
type Config struct {
	App       App
	StatePath string // the queue and the last reports, wcl.json
	Enabled   func() bool
	Mode      func() Mode
	Installs  func() []Install
	// GameRunning reports whether the client in dir runs. It is called from the manager's goroutine only.
	GameRunning func(ctx context.Context, dir string) bool
	Notify      func(title, message string)
	OnChange    func()
	Logger      *slog.Logger
	Now         func() time.Time
	Poll        time.Duration // default 5 s
}

// The manager's patience.
const (
	// startWait is how long a started Archon may take to begin before the window says it waits for the sign-in.
	startWait = 90 * time.Second
	// liveGrace is how long the live report stays after the game closed, for Archon to read the log's end.
	liveGrace = 20 * time.Second
	// closeGrace is how long Archon gets to close by itself before it is ended.
	closeGrace = 10 * time.Second
	// goneAfter: an Archon that was started and has no process this long after has closed (it may take a moment
	// to appear in the process table).
	goneAfter = 30 * time.Second
	// stallAfter ends an upload that began and gave no report for this long.
	stallAfter = 45 * time.Minute
	// writingWithin: a log written this recently is being recorded.
	writingWithin = 2 * time.Minute
	// coveredWithin: a log archived this soon after its live report closed is the log that report covered.
	coveredWithin = 10 * time.Minute
	// maxTries is how many launches one log gets.
	maxTries = 3
	// retryEvery spaces the launches for a log that failed.
	retryEvery = 5 * time.Minute
	// failShown is how long a failure stays in the window when nothing else happens.
	failShown = 10 * time.Minute
	keepDone  = 100
)

// Item is a finished log waiting for upload: Sidekick's own copy, with the name the game gave the log.
type Item struct {
	Key       string    `json:"key"`
	Path      string    `json:"path"`
	Size      int64     `json:"size"`
	At        time.Time `json:"at"`
	Tries     int       `json:"tries,omitempty"`
	NotBefore time.Time `json:"not_before,omitempty"`
}

// Report is a log on the site.
type Report struct {
	Code string    `json:"code"`
	At   time.Time `json:"at"`
	Live bool      `json:"live,omitempty"`
	Name string    `json:"name,omitempty"`
}

type saved struct {
	Queue []Item            `json:"queue,omitempty"`
	Done  map[string]Report `json:"done,omitempty"`
	Last  *Report           `json:"last,omitempty"`
	// SignedIn is whether somebody is signed in in Archon, as its log told up to LogMark.
	SignedIn bool        `json:"signed_in,omitempty"`
	LogMark  archon.Mark `json:"log_mark,omitzero"`
}

// session is one launch of Archon by the manager.
type session struct {
	live      bool
	key       string // the queued log being uploaded (upload only)
	dir       string // the client whose game the live report follows (live only)
	logDir    string // the folder Archon live logs (live only)
	file      string // the log in hand
	launched  time.Time
	mark      archon.Mark
	seen      bool // Archon's process was seen
	started   bool // the operation began
	startedAt time.Time
	code      string
	errText   string
	gameGone  time.Time // when the game was first seen closed (live only)
	stopping  time.Time // when Archon was asked to close
	forced    bool
	outcome   func() // what to record once Archon is gone
}

// Manager runs the uploads.
type Manager struct {
	cfg Config

	mu      sync.Mutex
	st      saved
	status  Status
	session *session
	// lastLive is the live report that closed last, with the folder it covered.
	lastLive struct {
		logDir string
		report Report
		ended  time.Time
		clean  bool // closed because the game closed, so the report has the whole log
	}
	// liveGaveUp are logs whose live report ended early; they are not taken live again.
	liveGaveUp map[string]bool
	closing    time.Time // the user asked to close Archon
	failUntil  time.Time // a failure stays in the window until then
	kick       chan struct{}
}

// New makes a manager and reads its saved queue.
func New(cfg Config) *Manager {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Poll <= 0 {
		cfg.Poll = 5 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	m := &Manager{cfg: cfg, liveGaveUp: map[string]bool{}, kick: make(chan struct{}, 1)}
	if b, err := os.ReadFile(cfg.StatePath); err == nil {
		if err := json.Unmarshal(b, &m.st); err != nil {
			cfg.Logger.Warn("read warcraft logs state", "err", err)
		}
		m.moveQueue()
	}
	if m.st.Done == nil {
		m.st.Done = map[string]Report{}
	}
	if m.st.Last != nil && m.st.LogMark == (archon.Mark{}) {
		m.st.SignedIn = true // reports made before 0.41.0 tell of a sign-in, until Archon's log says otherwise
	}
	return m
}

// moveQueue moves the queued copies out of the archive folder's name from before 0.39.0.
func (m *Manager) moveQueue() {
	moved := false
	for i := range m.st.Queue {
		it := &m.st.Queue[i]
		if install, ok := legacy.ArchiveInstall(it.Path); ok {
			if err := legacy.MoveArchives(install); err != nil {
				m.cfg.Logger.Warn("move the archived logs to the new folder", "install", install, "err", err)
			}
		}
		if path := legacy.ArchivePath(it.Path); path != it.Path {
			it.Path, moved = path, true
		}
	}
	if moved {
		m.save()
	}
}

// Run works until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	tick := time.NewTicker(m.cfg.Poll)
	defer tick.Stop()
	for {
		m.Step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-m.kick:
		}
	}
}

// Wake makes the manager look again now, after a setting changed.
func (m *Manager) Wake() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// Status is the manager's state.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

func (m *Manager) save() {
	b, err := json.MarshalIndent(m.st, "", "  ")
	if err == nil {
		tmp := m.cfg.StatePath + ".tmp"
		if err = os.WriteFile(tmp, b, 0o600); err == nil {
			err = os.Rename(tmp, m.cfg.StatePath)
		}
	}
	if err != nil {
		m.cfg.Logger.Warn("save warcraft logs state", "err", err)
	}
}

func (m *Manager) record(key string, r Report) {
	m.st.Done[key] = r
	m.st.Last = &r
	if len(m.st.Done) > keepDone {
		oldest, at := "", time.Time{}
		for k, d := range m.st.Done {
			if oldest == "" || d.At.Before(at) {
				oldest, at = k, d.At
			}
		}
		delete(m.st.Done, oldest)
	}
}

// Enqueue takes a finished log: snapshot is the archived copy, source the log it was archived from (its name is
// the game's, which Archon reads the date from), key what tells this log from any other. A log the live report
// covered is recorded as that report; any other gets its own copy and waits for upload. It returns the report's
// address when the log is on the site already.
func (m *Manager) Enqueue(snapshot, source, key string, size int64) (reportURL string, err error) {
	if !m.cfg.Enabled() || key == "" {
		return "", nil
	}
	now := m.cfg.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.st.Done[key]; ok {
		return archon.ReportURL(r.Code), nil
	}
	for _, it := range m.st.Queue {
		if it.Key == key {
			return "", nil
		}
	}
	name, logDir := filepath.Base(source), filepath.Dir(source)
	if r, ok := m.coveredBy(logDir, now); ok {
		r.Name = name
		m.record(key, r)
		m.save()
		m.cfg.Logger.Info("warcraft logs live report has the log", "file", source, "report", r.Code)
		return archon.ReportURL(r.Code), nil
	}
	// The copy sits beside the archive, on the game's disk, so it is a hard link and takes no room.
	dir := filepath.Join(filepath.Dir(filepath.Dir(snapshot)), "warcraftlogs", safeName(key))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	_ = os.Remove(path)
	if err := os.Link(snapshot, path); err != nil {
		if err := copyFile(snapshot, path); err != nil {
			return "", err
		}
	}
	m.st.Queue = append(m.st.Queue, Item{Key: key, Path: path, Size: size, At: now})
	m.save()
	m.cfg.Logger.Info("warcraft logs upload queued", "file", path, "size", size)
	m.Wake()
	return "", nil
}

// coveredBy is the live report that has the log of logDir: the one running there, or the one that closed there
// moments ago because the game closed.
func (m *Manager) coveredBy(logDir string, now time.Time) (Report, bool) {
	if s := m.session; s != nil && s.live && s.code != "" && s.stopping.IsZero() && sameDir(s.logDir, logDir) {
		return Report{Code: s.code, At: now, Live: true}, true
	}
	if l := m.lastLive; l.clean && sameDir(l.logDir, logDir) && now.Sub(l.ended) < coveredWithin {
		return l.report, true
	}
	return Report{}, false
}

func sameDir(a, b string) bool { return a != "" && filepath.Clean(a) == filepath.Clean(b) }

func safeName(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			out = append(out, r)
		}
	}
	if len(out) > 40 {
		out = out[:40]
	}
	if len(out) == 0 {
		return "log"
	}
	return string(out)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(to)
		return err
	}
	return out.Close()
}

// OpenApp opens the Archon App for the user, to sign in or to choose the game and the guild.
func (m *Manager) OpenApp() error {
	exe, ok := m.cfg.App.Find()
	if !ok {
		return errors.New("the Archon App is not installed")
	}
	return m.cfg.App.Start(exe, nil)
}

// CloseApp closes the Archon App at the user's request, so the manager can start it with its command.
func (m *Manager) CloseApp() {
	m.mu.Lock()
	m.closing = m.cfg.Now()
	m.mu.Unlock()
	m.Wake()
}

// readSignIn follows Archon's log for who is signed in there. An operation that ran is a sign-in too.
func (m *Manager) readSignIn() {
	m.mu.Lock()
	from := m.st.LogMark
	m.mu.Unlock()
	events, mark := m.cfg.App.LogRead(from)
	m.mu.Lock()
	defer m.mu.Unlock()
	was := m.st.SignedIn
	for _, ev := range events {
		switch ev.Kind {
		case archon.SignedIn, archon.Started, archon.Report:
			m.st.SignedIn = true
		case archon.SignedOut:
			m.st.SignedIn = false
		}
	}
	m.st.LogMark = mark
	if m.st.SignedIn != was {
		m.cfg.Logger.Info("archon sign-in", "signed_in", m.st.SignedIn)
		m.save()
	}
}

// untouched tells that the site is off and nothing of Archon is in hand: then it is left alone.
func (m *Manager) untouched(enabled bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !enabled && m.session == nil && m.closing.IsZero()
}

// Step looks at Archon and the queue once and does what is due. Run calls it; tests call it directly.
func (m *Manager) Step(ctx context.Context) {
	now := m.cfg.Now()
	enabled := m.cfg.Enabled()
	mode := m.cfg.Mode()
	var pids []int32
	if !m.untouched(enabled) {
		var err error
		if pids, err = m.cfg.App.Running(ctx); err != nil {
			m.cfg.Logger.Warn("list processes", "err", err)
			return
		}
		m.readSignIn()
	}

	m.mu.Lock()
	before := m.status
	if m.session != nil {
		m.follow(ctx, now, pids, enabled && mode == ModeLive)
	} else {
		m.idle(ctx, now, pids, enabled, mode)
	}
	m.status.Queued = len(m.st.Queue)
	m.status.AppOpen = len(pids) > 0
	changed := m.status != before
	m.mu.Unlock()
	if changed && m.cfg.OnChange != nil {
		m.cfg.OnChange()
	}
}

// rest is the status with nothing in hand: the last report, if there is one.
func (m *Manager) rest(state State, detail string) {
	m.status = Status{State: state, Detail: detail}
	if m.st.Last != nil {
		m.status.ReportURL, m.status.At = archon.ReportURL(m.st.Last.Code), m.st.Last.At
		if state == Ready {
			m.status.State = Done
		}
	}
}

// idle runs with no Archon of the manager's own: it starts the next operation when there is one.
func (m *Manager) idle(ctx context.Context, now time.Time, pids []int32, enabled bool, mode Mode) {
	open := len(pids) > 0
	if !m.closing.IsZero() {
		// The user asked to close their Archon: ask it, then end it.
		switch {
		case !open, now.Sub(m.closing) > 6*closeGrace:
			m.closing = time.Time{}
		case now.Sub(m.closing) > closeGrace:
			m.cfg.App.Stop(pids, true)
		default:
			m.cfg.App.Stop(pids, false)
		}
	}
	if !enabled {
		m.status = Status{State: Off}
		return
	}
	exe, ok := m.cfg.App.Find()
	if !ok {
		m.rest(NoApp, "Install the Archon App: Warcraft Logs takes uploads only from it.")
		return
	}

	if !m.st.SignedIn {
		m.rest(SignIn, "Sign in to Warcraft Logs in the Archon App and choose World of Warcraft: Forever. Until then Sidekick does not start it.")
		return
	}

	var next *session
	if mode == ModeLive {
		next = m.liveCandidate(ctx, now)
	}
	if next == nil {
		for i := range m.st.Queue {
			if it := &m.st.Queue[i]; !now.Before(it.NotBefore) {
				if _, err := os.Stat(it.Path); err != nil {
					m.cfg.Logger.Warn("queued log is gone", "file", it.Path, "err", err)
					m.dropItem(it.Key)
					m.save()
					return
				}
				next = &session{key: it.Key, file: it.Path}
				break
			}
		}
	}
	if next == nil {
		if m.status.State == Failed && (len(m.st.Queue) > 0 || now.Before(m.failUntil)) {
			return // keep saying why: a failed log waits for its next try
		}
		m.rest(Ready, "")
		return
	}
	if open {
		m.rest(Blocked, "The Archon App is open and takes no command while it runs. Close it, and Sidekick starts it with the upload.")
		m.status.File = filepath.Base(next.file)
		return
	}

	args := archon.UploadArgs(next.file)
	if next.live {
		args = archon.LiveArgs(next.logDir)
	}
	next.mark = m.cfg.App.LogEnd()
	next.launched = now
	if err := m.cfg.App.Start(exe, args); err != nil {
		m.cfg.Logger.Error("start archon", "err", err)
		m.rest(Failed, "Couldn't start the Archon App.")
		return
	}
	m.cfg.Logger.Info("archon started", "live", next.live, "file", next.file)
	m.session = next
	m.status = Status{State: Starting, File: filepath.Base(next.file)}
}

// liveCandidate is the log to take live: the one a running client wrote to moments ago.
func (m *Manager) liveCandidate(ctx context.Context, now time.Time) *session {
	for _, in := range m.cfg.Installs() {
		if !m.cfg.GameRunning(ctx, in.Dir) {
			continue
		}
		var newest string
		var at time.Time
		for _, g := range in.Globs {
			matches, _ := filepath.Glob(g)
			for _, p := range matches {
				if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() > 0 && fi.ModTime().After(at) {
					newest, at = p, fi.ModTime()
				}
			}
		}
		if newest == "" || now.Sub(at) > writingWithin || m.liveGaveUp[newest] {
			continue
		}
		return &session{live: true, dir: in.Dir, logDir: filepath.Dir(newest), file: newest}
	}
	return nil
}

func (m *Manager) dropItem(key string) {
	for i, it := range m.st.Queue {
		if it.Key == key {
			_ = os.Remove(it.Path)
			_ = os.Remove(filepath.Dir(it.Path))
			m.st.Queue = append(m.st.Queue[:i], m.st.Queue[i+1:]...)
			return
		}
	}
}

// follow runs while an Archon the manager started is in hand.
func (m *Manager) follow(ctx context.Context, now time.Time, pids []int32, liveWanted bool) {
	s := m.session
	m.closing = time.Time{}
	alive := len(pids) > 0
	if alive {
		s.seen = true
	}
	events, mark := m.cfg.App.LogRead(s.mark)
	s.mark = mark
	wrongGame := false
	for _, ev := range events {
		switch ev.Kind {
		case archon.Started:
			if ev.Live != s.live {
				continue
			}
			s.started, s.startedAt = true, now
			if !ev.IsForever() {
				wrongGame = true
			}
		case archon.Report:
			// A report means the operation runs, even if its first line was not recognized.
			if !s.started {
				s.started, s.startedAt = true, now
			}
			s.code = ev.Code
		case archon.Failed:
			s.errText = ev.Text
			m.cfg.Logger.Warn("archon uploader error", "text", ev.Text)
		}
	}

	if !s.stopping.IsZero() {
		switch {
		case !alive:
			m.session = nil
			if s.outcome != nil {
				s.outcome()
			}
		case !s.forced && now.Sub(s.stopping) > closeGrace:
			s.forced = true
			m.cfg.App.Stop(pids, true)
		}
		return
	}
	stop := func(force bool, outcome func()) {
		s.stopping, s.forced, s.outcome = now, force, outcome
		m.cfg.App.Stop(pids, force)
	}

	switch {
	case wrongGame:
		// Archon is set to another game and would file the log on another site: end it at once.
		m.cfg.Logger.Error("archon is set to another game")
		stop(true, func() {
			m.failed(s, now, "The Archon App is set to another game. Choose World of Warcraft: Forever in it.")
		})
	case !alive && (s.seen || now.Sub(s.launched) > goneAfter):
		m.session = nil
		m.closed(s, now)
	case s.live:
		m.followLive(ctx, s, now, liveWanted, stop)
	case s.code != "":
		// The file is on the site and the report is closed: Archon has nothing more to do.
		r := Report{Code: s.code, At: now, Name: filepath.Base(s.file)}
		key := s.key
		stop(false, func() {
			m.record(key, r)
			m.dropItem(key)
			m.save()
			m.rest(Ready, "")
			m.cfg.Logger.Info("warcraft logs report", "code", r.Code, "file", r.Name)
			if m.cfg.Notify != nil {
				m.cfg.Notify(Name, "Your log is on Warcraft Logs.")
			}
		})
		m.status = Status{State: Uploading, File: filepath.Base(s.file), ReportURL: archon.ReportURL(s.code), At: now}
	case s.started && now.Sub(s.startedAt) > stallAfter:
		stop(true, func() { m.failed(s, now, "The upload to Warcraft Logs stalled.") })
	case s.started:
		m.status = Status{State: Uploading, File: filepath.Base(s.file)}
	case now.Sub(s.launched) > startWait:
		m.status = Status{
			State: SignIn, File: filepath.Base(s.file),
			Detail: "The Archon App is waiting. Sign in to Warcraft Logs in its window and choose World of Warcraft: Forever; the upload starts by itself.",
		}
	default:
		m.status = Status{State: Starting, File: filepath.Base(s.file)}
	}
}

func (m *Manager) followLive(ctx context.Context, s *session, now time.Time, wanted bool, stop func(bool, func())) {
	// endLive notes the report at once, so a log archived while Archon closes still counts as covered.
	endLive := func(clean bool) func() {
		if s.code != "" {
			r := Report{Code: s.code, At: now, Live: true, Name: filepath.Base(s.file)}
			m.st.Last = &r
			m.lastLive.logDir, m.lastLive.report, m.lastLive.ended, m.lastLive.clean = s.logDir, r, now, clean
			m.save()
		}
		if !clean {
			m.liveGaveUp[s.file] = true
		}
		return func() { m.rest(Ready, "") }
	}
	if !wanted {
		stop(false, endLive(false))
		return
	}
	if m.cfg.GameRunning(ctx, s.dir) {
		s.gameGone = time.Time{}
	} else if s.gameGone.IsZero() {
		s.gameGone = now
	} else if now.Sub(s.gameGone) > liveGrace {
		stop(false, endLive(s.code != ""))
		return
	}
	switch {
	case s.code != "":
		first := m.status.State != Live
		m.status = Status{State: Live, File: filepath.Base(s.file), ReportURL: archon.ReportURL(s.code), At: s.startedAt}
		if first {
			m.cfg.Logger.Info("warcraft logs live report", "code", s.code, "file", s.file)
			if m.cfg.Notify != nil {
				m.cfg.Notify(Name, "Your fights are live on Warcraft Logs. Open the report from Sidekick.")
			}
		}
	case s.started:
		m.status = Status{State: Starting, File: filepath.Base(s.file)}
	case now.Sub(s.launched) > startWait:
		m.status = Status{
			State: SignIn, File: filepath.Base(s.file),
			Detail: "The Archon App is waiting. Sign in to Warcraft Logs in its window and choose World of Warcraft: Forever; the upload starts by itself.",
		}
	default:
		m.status = Status{State: Starting, File: filepath.Base(s.file)}
	}
}

// closed handles an Archon that went away by itself, or was closed by the user, before the operation was over.
func (m *Manager) closed(s *session, now time.Time) {
	if s.live {
		if s.code != "" {
			r := Report{Code: s.code, At: now, Live: true, Name: filepath.Base(s.file)}
			m.st.Last = &r
			m.save()
		}
		// The report may lack the log's end: the log is uploaded whole after the game.
		m.liveGaveUp[s.file] = true
		m.lastLive.clean = false
		m.rest(Ready, "")
		m.cfg.Logger.Warn("archon closed during the live report", "file", s.file)
		if m.cfg.Notify != nil {
			m.cfg.Notify(Name, "The live report on Warcraft Logs stopped. The log will upload when the game closes.")
		}
		return
	}
	if s.code != "" { // the report was made before the close was noticed
		r := Report{Code: s.code, At: now, Name: filepath.Base(s.file)}
		m.record(s.key, r)
		m.dropItem(s.key)
		m.save()
		m.rest(Ready, "")
		return
	}
	detail := "The Archon App closed before the upload finished."
	if !s.started {
		detail = "The Archon App closed before the upload began. Sign in to Warcraft Logs in it and choose World of Warcraft: Forever."
	}
	m.failed(s, now, detail)
}

// failed records a failed upload: the log waits for its next try, and after the last one it is given up.
func (m *Manager) failed(s *session, now time.Time, detail string) {
	m.cfg.Logger.Warn("warcraft logs upload failed", "file", s.file, "detail", detail, "archon", s.errText)
	m.failUntil = now.Add(failShown)
	if s.live {
		m.liveGaveUp[s.file] = true
		m.rest(Failed, detail)
		return
	}
	tries := 0
	for i := range m.st.Queue {
		if it := &m.st.Queue[i]; it.Key == s.key {
			it.Tries++
			it.NotBefore = now.Add(retryEvery)
			tries = it.Tries
		}
	}
	gaveUp := tries >= maxTries
	if gaveUp {
		m.dropItem(s.key)
		detail = "The upload to Warcraft Logs failed three times and was given up. Upload the log in the Archon App."
	}
	m.save()
	m.rest(Failed, detail)
	if m.cfg.Notify != nil && (gaveUp || tries == 1) {
		m.cfg.Notify("Warcraft Logs upload failed", detail)
	}
}
