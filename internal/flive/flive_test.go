package flive

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/flogs"
)

const (
	header = "12/10/2026 20:58:25.3702  COMBAT_LOG_VERSION,22,ADVANCED_LOG_ENABLED,1,BUILD_VERSION,1.60.1,PROJECT_ID,18\n"
	aura   = "12/10/2026 20:58:25.9912  SPELL_AURA_APPLIED,Player-1,\"A\",0x511,0x0,Player-1,\"A\",0x511,0x0,20217,\"Kings\",0x2,BUFF\n"
	hit    = "12/10/2026 21:02:11.1234  SPELL_DAMAGE,Player-1,\"A\",0x511,0x0,Creature-0-1,\"Boss\",0xa48,0x0,25288,\"Strike\",0x1,500\n"
)

type sent struct {
	report, seq int64
	data        string
}

type fakeAPI struct {
	mu       sync.Mutex
	nextID   int64
	starts   []flogs.LiveStart
	segs     []sent
	segErrs  []error // returned in turn before segments succeed
	startErr error
	beats    int
	finals   []int64
}

func (f *fakeAPI) LiveStart(_ context.Context, s flogs.LiveStart) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return 0, f.startErr
	}
	f.nextID++
	f.starts = append(f.starts, s)
	return 100 + f.nextID, nil
}

func (f *fakeAPI) LiveSegment(_ context.Context, reportID, seq int64, gz []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return err
	}
	raw, _ := io.ReadAll(zr)
	if len(f.segErrs) > 0 {
		err := f.segErrs[0]
		f.segErrs = f.segErrs[1:]
		f.segs = append(f.segs, sent{reportID, seq, "FAILED:" + string(raw)})
		return err
	}
	f.segs = append(f.segs, sent{reportID, seq, string(raw)})
	return nil
}

func (f *fakeAPI) LiveHeartbeat(context.Context, int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beats++
	return nil
}

func (f *fakeAPI) LiveFinalize(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finals = append(f.finals, id)
	return nil
}

func (f *fakeAPI) ReportURL(id int64) string { return "https://foreverlogs.gg/reports/" + itoa(id) }

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// delivered is what a report got, in order, from the segments the site took.
func (f *fakeAPI) delivered(report int64) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var b strings.Builder
	for _, s := range f.segs {
		if s.report == report && !strings.HasPrefix(s.data, "FAILED:") {
			b.WriteString(s.data)
		}
	}
	return b.String()
}

type rig struct {
	t       *testing.T
	api     *fakeAPI
	m       *Manager
	dir     string
	log     string
	state   string
	now     time.Time
	running bool
	off     bool
	ctx     context.Context
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	logs := filepath.Join(dir, "Logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	r := &rig{
		t: t, api: &fakeAPI{}, dir: dir, log: filepath.Join(logs, "WoWCombatLog-121026_205825.txt"),
		state: filepath.Join(dir, "live.json"), now: time.Date(2026, 12, 10, 21, 0, 0, 0, time.UTC), running: true,
		ctx: context.Background(),
	}
	r.m = r.manager()
	return r
}

func (r *rig) manager() *Manager {
	return New(Config{
		API: r.api, StatePath: r.state,
		Installs: func() []Install {
			if r.off {
				return nil
			}
			return []Install{{Dir: r.dir, Globs: []string{filepath.Join(r.dir, "Logs", "WoWCombatLog-*.txt")}}}
		},
		Running: func(context.Context, string) bool { return r.running },
		Report: func(path string) flogs.LiveStart {
			return flogs.LiveStart{Title: "Chain Reaction " + filepath.Base(path), GuildID: 58}
		},
		Now: func() time.Time { return r.now },
	})
}

func (r *rig) write(s string) {
	r.t.Helper()
	f, err := os.OpenFile(r.log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := f.WriteString(s); err != nil {
		r.t.Fatal(err)
	}
	_ = f.Close()
}

// step moves the clock and polls.
func (r *rig) step(d time.Duration) {
	r.now = r.now.Add(d)
	r.m.tick(r.ctx)
}

func (r *rig) size() int64 {
	fi, err := os.Stat(r.log)
	if err != nil {
		r.t.Fatal(err)
	}
	return fi.Size()
}

func TestLiveFollowsARaid(t *testing.T) {
	r := newRig(t)
	r.write(header + aura)
	r.step(0) // seen, not grown
	r.write(aura)
	r.step(time.Second) // grew, but no fight yet
	if len(r.api.starts) != 0 {
		t.Fatalf("a report opened without a fight: %v", r.api.starts)
	}
	r.write(hit)
	r.step(time.Second)
	if len(r.api.starts) != 1 || r.api.starts[0].GuildID != 58 {
		t.Fatalf("starts %v", r.api.starts)
	}
	if got := r.m.Active(); got != "https://foreverlogs.gg/reports/101" {
		t.Fatalf("active %q", got)
	}
	r.step(time.Second) // the backlog goes at once
	if got := r.api.delivered(101); got != header+aura+aura+hit {
		t.Fatalf("first segment %q", got)
	}

	// A cut line waits for its end; whole lines go after five seconds.
	r.write(hit + hit[:20])
	r.step(time.Second)
	if len(r.api.segs) != 1 {
		t.Fatalf("sent before five seconds: %d segments", len(r.api.segs))
	}
	r.step(5 * time.Second)
	if got := r.api.delivered(101); got != header+aura+aura+hit+hit {
		t.Fatalf("after flush %q", got)
	}
	if r.api.segs[1].seq != 2 {
		t.Errorf("second seq %d", r.api.segs[1].seq)
	}
	r.step(30 * time.Second)
	if r.api.beats == 0 {
		t.Error("no heartbeat")
	}
	// A manual upload while the game runs points at the live report.
	if url, ok := r.m.Covered(r.ctx, r.log, r.size()); !ok || url != "https://foreverlogs.gg/reports/101" {
		t.Errorf("covered while live: %q %v", url, ok)
	}

	// The game closes: the cut line goes too, with its newline, and the report is finalized.
	r.running = false
	r.step(5 * time.Second)
	r.step(5 * time.Second)
	if len(r.api.finals) != 1 || r.api.finals[0] != 101 {
		t.Fatalf("finals %v", r.api.finals)
	}
	if got := r.api.delivered(101); got != header+aura+aura+hit+hit+hit[:20]+"\n" {
		t.Fatalf("at exit %q", got)
	}
	if r.m.Active() != "" {
		t.Error("still active after exit")
	}
	if url, ok := r.m.Covered(r.ctx, r.log, r.size()); !ok || url != "https://foreverlogs.gg/reports/101" {
		t.Errorf("covered after exit: %q %v", url, ok)
	}
	// Another log is not covered.
	if _, ok := r.m.Covered(r.ctx, filepath.Join(r.dir, "Logs", "WoWCombatLog-121026_200502.txt"), 10); ok {
		t.Error("an unknown log is covered")
	}
}

func TestLiveRetriesTheSameSegment(t *testing.T) {
	r := newRig(t)
	r.write(header)
	r.step(0)
	r.write(hit)
	r.api.segErrs = []error{errors.New("connection reset")}
	r.step(time.Second) // opens
	r.step(time.Second) // segment 1 fails
	r.write(hit)
	r.step(2 * time.Second) // still backing off
	if len(r.api.segs) != 1 {
		t.Fatalf("retried too soon: %d", len(r.api.segs))
	}
	r.step(5 * time.Second)
	if len(r.api.segs) < 2 || r.api.segs[1].seq != 1 || r.api.segs[1].data != header+hit {
		t.Fatalf("retry %+v", r.api.segs)
	}
	r.step(5 * time.Second)
	if got := r.api.delivered(101); got != header+hit+hit {
		t.Fatalf("delivered %q", got)
	}
}

func TestLiveSurvivesARestart(t *testing.T) {
	r := newRig(t)
	r.write(header)
	r.step(0)
	r.write(hit)
	r.api.segErrs = []error{errors.New("offline")}
	r.step(time.Second)
	r.step(time.Second) // segment 1 in flight, not taken

	// Sidekick restarts: the report and the segment in flight are read back.
	r.write(hit)
	r.m = r.manager()
	r.step(time.Second)
	if len(r.api.starts) != 1 {
		t.Fatalf("a second report opened: %d", len(r.api.starts))
	}
	if got := r.api.segs[len(r.api.segs)-1]; got.seq != 1 || got.data != header+hit {
		t.Fatalf("resent %+v", got)
	}
	r.step(5 * time.Second)
	if got := r.api.delivered(101); got != header+hit+hit {
		t.Fatalf("delivered %q", got)
	}
}

func TestLiveIdleCloseAndResume(t *testing.T) {
	r := newRig(t)
	r.write(header)
	r.step(0)
	r.write(hit)
	r.step(time.Second)
	r.step(time.Second)
	// An hour of auras, no fight.
	for i := 0; i < 13; i++ {
		r.write(aura)
		r.step(5 * time.Minute)
	}
	if len(r.api.finals) != 1 {
		t.Fatalf("not closed after an idle hour: finals %v", r.api.finals)
	}
	end := r.size()
	if url, ok := r.m.Covered(r.ctx, r.log, end); !ok || url != "https://foreverlogs.gg/reports/101" {
		t.Fatalf("idle-closed log not covered: %q %v", url, ok)
	}
	r.write(aura)
	if _, ok := r.m.Covered(r.ctx, r.log, r.size()); !ok {
		t.Fatal("auras after an idle close uncovered the log")
	}
	// A new fight opens a second report that starts where the first ended, after the log's header line.
	r.write(hit)
	r.step(time.Second)
	if len(r.api.starts) != 2 {
		t.Fatalf("starts %d", len(r.api.starts))
	}
	r.step(time.Second)
	got := r.api.delivered(102)
	if !strings.HasPrefix(got, header) || !strings.HasSuffix(got, aura+hit) || strings.Count(got, hit) != 1 {
		t.Fatalf("second report %q", got)
	}
	if url, ok := r.m.Covered(r.ctx, r.log, r.size()); !ok || url != "https://foreverlogs.gg/reports/102" {
		t.Errorf("covered %q %v", url, ok)
	}
}

func TestLiveClosedOnTheSite(t *testing.T) {
	r := newRig(t)
	r.write(header)
	r.step(0)
	r.write(hit)
	r.api.segErrs = []error{flogs.ErrLiveClosed}
	r.step(time.Second)
	r.step(time.Second)
	if _, ok := r.m.Covered(r.ctx, r.log, r.size()); ok {
		t.Fatal("a failed report covers the log")
	}
	r.write(hit)
	r.step(10 * time.Second)
	if len(r.api.starts) != 1 {
		t.Fatalf("live restarted for a failed log: %d", len(r.api.starts))
	}
}

func TestLiveTurnedOff(t *testing.T) {
	r := newRig(t)
	r.write(header)
	r.step(0)
	r.write(hit)
	r.step(time.Second)
	r.step(time.Second)
	r.write(hit + hit[:10])
	r.off = true
	r.step(5 * time.Second)
	if len(r.api.finals) != 1 {
		t.Fatalf("finals %v", r.api.finals)
	}
	// Turned off, the whole lines go and the cut one stays out.
	if got := r.api.delivered(101); got != header+hit+hit {
		t.Fatalf("delivered %q", got)
	}
}

func TestLiveUnavailable(t *testing.T) {
	r := newRig(t)
	r.api.startErr = flogs.ErrLiveUnavailable
	r.write(header)
	r.step(0)
	r.write(hit)
	r.step(time.Second)
	r.api.startErr = nil
	r.write(hit)
	r.step(time.Hour)
	if len(r.api.starts) != 0 {
		t.Fatalf("asked again within six hours: %d", len(r.api.starts))
	}
	if _, ok := r.m.Covered(r.ctx, r.log, r.size()); ok {
		t.Fatal("covered without a report")
	}
}

func TestLiveNewerLog(t *testing.T) {
	r := newRig(t)
	r.write(header)
	r.step(0)
	r.write(hit)
	r.step(time.Second)
	r.step(time.Second)
	// The game starts a new log: the old report closes, a new one opens for the new log.
	newer := filepath.Join(r.dir, "Logs", "WoWCombatLog-121026_230000.txt")
	if err := os.WriteFile(newer, []byte(header), 0o600); err != nil {
		t.Fatal(err)
	}
	r.step(time.Second)
	f, _ := os.OpenFile(newer, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(hit)
	_ = f.Close()
	r.step(time.Second)
	r.step(time.Second)
	if len(r.api.finals) != 1 || r.api.finals[0] != 101 || len(r.api.starts) != 2 {
		t.Fatalf("finals %v starts %d", r.api.finals, len(r.api.starts))
	}
	if r.m.Active() != "https://foreverlogs.gg/reports/102" {
		t.Errorf("active %q", r.m.Active())
	}
}

func TestIsCombat(t *testing.T) {
	for line, want := range map[string]bool{
		hit:    true,
		aura:   false,
		header: false,
		"12/10/2026 21:02:11.1234  SWING_DAMAGE,Player-1": true,
		"6/8 14:44:30.799  RANGE_MISSED,x":                true,
		"SPELL_DAMAGE,x":                                  false,
		"":                                                false,
	} {
		if got := isCombat([]byte(strings.TrimSuffix(line, "\n"))); got != want {
			t.Errorf("%q: %v", line, got)
		}
	}
}

func TestLiveRefusals(t *testing.T) {
	// A segment the site refuses for good stops the report; the upload at exit sends the log.
	r := newRig(t)
	r.write(header)
	r.step(0)
	r.write(hit)
	r.api.segErrs = []error{&flogs.Error{Status: 400, Message: "bad segment"}}
	r.step(time.Second)
	r.step(time.Second)
	if _, ok := r.m.Covered(r.ctx, r.log, r.size()); ok {
		t.Fatal("a refused report covers the log")
	}
	if len(r.api.finals) != 1 {
		t.Errorf("the refused report was not finalized: %v", r.api.finals)
	}

	// A report the site will not open is not asked for again within six hours.
	r = newRig(t)
	r.api.startErr = &flogs.Error{Status: 403, Message: "not a member"}
	r.write(header)
	r.step(0)
	r.write(hit)
	r.step(time.Second)
	r.api.startErr = nil
	r.step(time.Minute)
	if len(r.api.starts) != 0 {
		t.Fatalf("asked again: %d", len(r.api.starts))
	}
	r.step(6 * time.Hour)
	if len(r.api.starts) != 1 {
		t.Fatalf("not asked after six hours: %d", len(r.api.starts))
	}
}
