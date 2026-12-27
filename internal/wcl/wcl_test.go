package wcl

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Danpiel/cr-sidekick/internal/archon"
)

// fakeApp is an Archon App that does what the test tells it.
type fakeApp struct {
	installed bool
	pids      []int32
	starts    [][]string
	stops     []bool         // each Stop's force
	events    []archon.Event // Archon's log
	looks     int            // how often the manager looked at the app or its log
	// closesOnAsk makes a polite Stop close the app.
	closesOnAsk bool
}

func (f *fakeApp) Find() (string, bool) { return "archon.exe", f.installed }
func (f *fakeApp) Running(context.Context) ([]int32, error) {
	f.looks++
	return f.pids, nil
}
func (f *fakeApp) log(ev ...archon.Event) { f.events = append(f.events, ev...) }
func (f *fakeApp) Start(_ string, args []string) error {
	f.starts = append(f.starts, args)
	f.pids = []int32{100}
	return nil
}
func (f *fakeApp) Stop(_ []int32, force bool) {
	f.stops = append(f.stops, force)
	if force || f.closesOnAsk {
		f.pids = nil
	}
}
func (f *fakeApp) LogEnd() archon.Mark { return archon.Mark{File: "log", Offset: int64(len(f.events))} }
func (f *fakeApp) LogRead(m archon.Mark) ([]archon.Event, archon.Mark) {
	f.looks++
	return f.events[m.Offset:], f.LogEnd()
}

type fixture struct {
	t       *testing.T
	app     *fakeApp
	m       *Manager
	now     time.Time
	enabled bool
	mode    Mode
	game    bool
	install string
	notices []string
}

func newFixture(t *testing.T) *fixture {
	fx := &fixture{
		t: t, app: &fakeApp{installed: true, closesOnAsk: true, events: []archon.Event{{Kind: archon.SignedIn}}},
		enabled: true, mode: ModeAfter,
		now: time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC), install: t.TempDir(),
	}
	require.NoError(t, os.MkdirAll(filepath.Join(fx.install, "Logs"), 0o700))
	fx.m = New(Config{
		App: fx.app, StatePath: filepath.Join(t.TempDir(), "wcl.json"),
		Enabled: func() bool { return fx.enabled },
		Mode:    func() Mode { return fx.mode },
		Installs: func() []Install {
			return []Install{{Dir: fx.install, Globs: []string{filepath.Join(fx.install, "Logs", "WoWCombatLog*.txt")}}}
		},
		GameRunning: func(context.Context, string) bool { return fx.game },
		Notify:      func(_, msg string) { fx.notices = append(fx.notices, msg) },
		Now:         func() time.Time { return fx.now },
	})
	return fx
}

func (fx *fixture) step(d time.Duration) Status {
	fx.now = fx.now.Add(d)
	fx.m.Step(context.Background())
	return fx.m.Status()
}

// archived makes the engine's archived snapshot of a log and returns it with the log's own path.
func (fx *fixture) archived(name string) (snapshot, source string) {
	dir := filepath.Join(fx.install, "CRSidekick", "group-1")
	require.NoError(fx.t, os.MkdirAll(dir, 0o700))
	snapshot = filepath.Join(dir, "combat.txt")
	require.NoError(fx.t, os.WriteFile(snapshot, []byte("12/17/2026 20:00:00.000  COMBAT_LOG_VERSION\n"), 0o600))
	return snapshot, filepath.Join(fx.install, "Logs", name)
}

func TestOffAndNoApp(t *testing.T) {
	fx := newFixture(t)
	fx.enabled = false
	assert.Equal(t, Off, fx.step(0).State)
	snapshot, source := fx.archived("WoWCombatLog-121726_200000.txt")
	url, err := fx.m.Enqueue(snapshot, source, "k1", 44)
	require.NoError(t, err)
	assert.Empty(t, url)
	assert.Zero(t, fx.step(time.Second).Queued, "nothing is queued while the site is off")
	assert.Zero(t, fx.app.looks, "Archon is left alone while the site is off")

	fx.enabled, fx.app.installed = true, false
	st := fx.step(time.Second)
	assert.Equal(t, NoApp, st.State)
	assert.Empty(t, fx.app.starts)
}

// Nobody is signed in in Archon: Sidekick does not start it, live or after the game, until its log tells of a sign-in.
func TestArchonIsNotStartedBeforeTheSignIn(t *testing.T) {
	fx := newFixture(t)
	fx.app.events = nil
	fx.mode, fx.game = ModeLive, true
	log := filepath.Join(fx.install, "Logs", "WoWCombatLog-121726_200000.txt")
	require.NoError(t, os.WriteFile(log, []byte("fight\n"), 0o600))
	require.NoError(t, os.Chtimes(log, fx.now, fx.now))
	st := fx.step(time.Second)
	assert.Equal(t, SignIn, st.State)
	assert.Contains(t, st.Detail, "Sign in to Warcraft Logs")

	fx.mode, fx.game = ModeAfter, false
	snapshot, source := fx.archived("WoWCombatLog-121726_190000.txt")
	_, err := fx.m.Enqueue(snapshot, source, "k1", 44)
	require.NoError(t, err)
	st = fx.step(time.Second)
	assert.Equal(t, SignIn, st.State)
	assert.Equal(t, 1, st.Queued, "the log waits for the sign-in")
	fx.app.log(archon.Event{Kind: archon.SignedOut})
	assert.Equal(t, SignIn, fx.step(time.Second).State)
	assert.Empty(t, fx.app.starts)

	// The user opens Archon, signs in and closes it.
	require.NoError(t, fx.m.OpenApp())
	fx.app.log(archon.Event{Kind: archon.SignedIn})
	assert.Equal(t, Blocked, fx.step(time.Second).State)
	fx.app.pids = nil
	assert.Equal(t, Starting, fx.step(time.Second).State)
	assert.Len(t, fx.app.starts, 2, "the user's launch, then Sidekick's")

	// The sign-in is remembered; Archon's log is not read from its beginning again.
	again := New(fx.m.cfg)
	assert.True(t, again.st.SignedIn)
	assert.Equal(t, int64(2), again.st.LogMark.Offset)
}

func TestAReportFromBeforeTellsOfASignIn(t *testing.T) {
	state := filepath.Join(t.TempDir(), "wcl.json")
	raw, err := json.Marshal(saved{Last: &Report{Code: "abcDEF12"}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(state, raw, 0o600))
	assert.True(t, New(Config{StatePath: state}).st.SignedIn)
	assert.False(t, New(Config{StatePath: filepath.Join(t.TempDir(), "wcl.json")}).st.SignedIn)
}

func TestUploadAfterTheGame(t *testing.T) {
	fx := newFixture(t)
	snapshot, source := fx.archived("WoWCombatLog-121726_200000.txt")
	_, err := fx.m.Enqueue(snapshot, source, "k1", 44)
	require.NoError(t, err)
	_, err = fx.m.Enqueue(snapshot, source, "k1", 44)
	require.NoError(t, err, "the engine's retry offers the same log again")

	st := fx.step(time.Second)
	assert.Equal(t, Starting, st.State)
	require.Len(t, fx.app.starts, 1)
	args := fx.app.starts[0]
	assert.Equal(t, []string{"--operation-name", "uploadALog", "--file-path"}, args[:3])
	assert.Equal(t, "WoWCombatLog-121726_200000.txt", filepath.Base(args[3]), "Archon gets the game's file name")
	_, err = os.Stat(args[3])
	require.NoError(t, err)

	fx.app.log(archon.Event{Kind: archon.Started, BaseURL: archon.BaseURL})
	assert.Equal(t, Uploading, fx.step(5*time.Second).State)

	fx.app.log(archon.Event{Kind: archon.Report, Code: "abcDEF12"})
	st = fx.step(5 * time.Second)
	assert.Equal(t, Uploading, st.State, "Archon is closing")
	assert.Equal(t, []bool{false}, fx.app.stops, "Archon is asked to close, not ended")

	st = fx.step(5 * time.Second)
	assert.Equal(t, Done, st.State)
	assert.Equal(t, "https://forever.warcraftlogs.com/reports/abcDEF12", st.ReportURL)
	assert.Zero(t, st.Queued)
	_, err = os.Stat(args[3])
	assert.True(t, os.IsNotExist(err), "the copy is removed")
	assert.Equal(t, []string{"Your log is on Warcraft Logs."}, fx.notices)

	// The same log offered again is on the site already; nothing starts.
	url, err := fx.m.Enqueue(snapshot, source, "k1", 44)
	require.NoError(t, err)
	assert.Equal(t, st.ReportURL, url)
	fx.step(5 * time.Second)
	assert.Len(t, fx.app.starts, 1)

	// The queue and the report outlive a restart.
	again := New(fx.m.cfg)
	again.Step(context.Background())
	assert.Equal(t, Done, again.Status().State)
}

func TestAnArchonTheUserOpenedIsLeftAlone(t *testing.T) {
	fx := newFixture(t)
	fx.app.pids = []int32{7}
	snapshot, source := fx.archived("WoWCombatLog-121726_200000.txt")
	_, err := fx.m.Enqueue(snapshot, source, "k1", 44)
	require.NoError(t, err)

	st := fx.step(time.Second)
	assert.Equal(t, Blocked, st.State)
	assert.True(t, st.AppOpen)
	assert.Empty(t, fx.app.starts)
	assert.Empty(t, fx.app.stops)

	fx.m.CloseApp() // the window's button
	fx.step(time.Second)
	assert.Equal(t, []bool{false}, fx.app.stops)
	assert.Equal(t, Starting, fx.step(time.Second).State)
	assert.Len(t, fx.app.starts, 1)
}

func TestWaitsForTheSignIn(t *testing.T) {
	fx := newFixture(t)
	snapshot, source := fx.archived("WoWCombatLog-121726_200000.txt")
	_, _ = fx.m.Enqueue(snapshot, source, "k1", 44)
	assert.Equal(t, Starting, fx.step(time.Second).State)
	st := fx.step(2 * time.Minute)
	assert.Equal(t, SignIn, st.State)
	assert.Contains(t, st.Detail, "Sign in to Warcraft Logs")
	assert.Empty(t, fx.app.stops, "Archon stays open for the sign-in")

	fx.app.log(archon.Event{Kind: archon.Started})
	assert.Equal(t, Uploading, fx.step(time.Minute).State)
}

func TestAnotherGameIsEndedAtOnce(t *testing.T) {
	fx := newFixture(t)
	snapshot, source := fx.archived("WoWCombatLog-121726_200000.txt")
	_, _ = fx.m.Enqueue(snapshot, source, "k1", 44)
	fx.step(time.Second)
	fx.app.log(archon.Event{Kind: archon.Started, BaseURL: "https://www.warcraftlogs.com"})
	fx.step(time.Second)
	assert.Equal(t, []bool{true}, fx.app.stops)
	st := fx.step(time.Second)
	assert.Equal(t, Failed, st.State)
	assert.Contains(t, st.Detail, "another game")
	assert.Equal(t, 1, st.Queued, "the log waits for another try")
}

func TestGivesUpAfterThreeTries(t *testing.T) {
	fx := newFixture(t)
	snapshot, source := fx.archived("WoWCombatLog-121726_200000.txt")
	_, _ = fx.m.Enqueue(snapshot, source, "k1", 44)
	for try := 1; try <= maxTries; try++ {
		assert.Equal(t, Starting, fx.step(retryEvery+time.Second).State, "try %d", try)
		fx.app.log(archon.Event{Kind: archon.Started})
		fx.step(time.Second)
		fx.app.pids = nil // Archon was closed mid-upload
		st := fx.step(time.Second)
		assert.Equal(t, Failed, st.State)
	}
	st := fx.m.Status()
	assert.Zero(t, st.Queued)
	assert.Contains(t, st.Detail, "given up")
	assert.Len(t, fx.app.starts, maxTries)
	assert.Equal(t, Failed, fx.step(time.Minute).State, "the failure stays in the window")
	assert.Equal(t, Ready, fx.step(failShown).State)
}

func TestLiveReportCoversTheLog(t *testing.T) {
	fx := newFixture(t)
	fx.mode, fx.game = ModeLive, true
	assert.Equal(t, Ready, fx.step(time.Second).State, "no log yet")

	log := filepath.Join(fx.install, "Logs", "WoWCombatLog-121726_200000.txt")
	require.NoError(t, os.WriteFile(log, []byte("fight\n"), 0o600))
	require.NoError(t, os.Chtimes(log, fx.now, fx.now))
	assert.Equal(t, Starting, fx.step(time.Second).State)
	require.Len(t, fx.app.starts, 1)
	assert.Equal(t, []string{"--operation-name", "liveLog", "--directory-path", filepath.Dir(log)}, fx.app.starts[0][:4])

	fx.app.log(archon.Event{Kind: archon.Started, Live: true}, archon.Event{Kind: archon.Report, Code: "LIVE0001"})
	st := fx.step(5 * time.Second)
	assert.Equal(t, Live, st.State)
	assert.Equal(t, "https://forever.warcraftlogs.com/reports/LIVE0001", st.ReportURL)
	assert.Len(t, fx.notices, 1)

	// The game closes: Archon gets a moment for the log's end, then is asked to close.
	fx.game = false
	assert.Equal(t, Live, fx.step(5*time.Second).State)
	assert.Empty(t, fx.app.stops)
	fx.step(liveGrace + time.Second)
	assert.Equal(t, []bool{false}, fx.app.stops)

	// The engine archives the log: the live report is its report, nothing is queued.
	snapshot, _ := fx.archived(filepath.Base(log))
	url, err := fx.m.Enqueue(snapshot, log, "k-live", 6)
	require.NoError(t, err)
	assert.Equal(t, "https://forever.warcraftlogs.com/reports/LIVE0001", url)
	st = fx.step(time.Second)
	assert.Equal(t, Done, st.State)
	assert.Zero(t, st.Queued)
	assert.Len(t, fx.app.starts, 1)
}

func TestLiveReportThatStoppedEarlyIsFollowedByAnUpload(t *testing.T) {
	fx := newFixture(t)
	fx.mode, fx.game = ModeLive, true
	log := filepath.Join(fx.install, "Logs", "WoWCombatLog-121726_200000.txt")
	require.NoError(t, os.WriteFile(log, []byte("fight\n"), 0o600))
	require.NoError(t, os.Chtimes(log, fx.now, fx.now))
	fx.step(time.Second)
	fx.app.log(archon.Event{Kind: archon.Started, Live: true}, archon.Event{Kind: archon.Report, Code: "LIVE0001"})
	assert.Equal(t, Live, fx.step(time.Second).State)

	fx.app.pids = nil // the user closed Archon during the raid
	fx.step(time.Second)
	require.NoError(t, os.Chtimes(log, fx.now, fx.now))
	fx.step(time.Second)
	assert.Len(t, fx.app.starts, 1, "the same log is not taken live again")

	fx.game = false
	snapshot, _ := fx.archived(filepath.Base(log))
	url, err := fx.m.Enqueue(snapshot, log, "k-live", 6)
	require.NoError(t, err)
	assert.Empty(t, url)
	assert.Equal(t, Starting, fx.step(time.Second).State)
	require.Len(t, fx.app.starts, 2)
	assert.Equal(t, "uploadALog", fx.app.starts[1][1])
}

func TestSwitchingLiveOffClosesTheReport(t *testing.T) {
	fx := newFixture(t)
	fx.mode, fx.game = ModeLive, true
	log := filepath.Join(fx.install, "Logs", "WoWCombatLog.txt")
	require.NoError(t, os.WriteFile(log, []byte("fight\n"), 0o600))
	require.NoError(t, os.Chtimes(log, fx.now, fx.now))
	fx.step(time.Second)
	fx.app.log(archon.Event{Kind: archon.Started, Live: true}, archon.Event{Kind: archon.Report, Code: "LIVE0001"})
	fx.step(time.Second)

	fx.app.closesOnAsk = false // Archon only hides to its tray
	fx.mode = ModeAfter
	fx.step(time.Second)
	assert.Equal(t, []bool{false}, fx.app.stops)
	fx.step(closeGrace + time.Second)
	assert.Equal(t, []bool{false, true}, fx.app.stops, "an Archon that does not close is ended")
	assert.Equal(t, Done, fx.step(time.Second).State)
}

// The copies queued by a version before 0.39.0 are in the archive folder's old name.
func TestTheQueueFollowsTheArchiveFolder(t *testing.T) {
	install, state := t.TempDir(), filepath.Join(t.TempDir(), "wcl.json")
	old := filepath.Join(install, "ChronicleSidekick", "warcraftlogs", "k1", "WoWCombatLog.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(old), 0o700))
	require.NoError(t, os.WriteFile(old, []byte("log"), 0o600))
	raw, err := json.Marshal(saved{Queue: []Item{{Key: "k1", Path: old, Size: 3}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(state, raw, 0o600))

	m := New(Config{StatePath: state})
	now := filepath.Join(install, "CRSidekick", "warcraftlogs", "k1", "WoWCombatLog.txt")
	require.Equal(t, now, m.st.Queue[0].Path)
	require.FileExists(t, now)
	require.NoDirExists(t, filepath.Join(install, "ChronicleSidekick"))
	require.Equal(t, now, New(Config{StatePath: state}).st.Queue[0].Path, "saved")
}
