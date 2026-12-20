package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Danpiel/cr-sidekick/internal/addon"
	"github.com/Danpiel/cr-sidekick/internal/store"
)

// The connection to the guild site: it says what Sidekick has, an "update" makes it check the release, and a change
// of what it has (an install) brings it back with the new report, the site's confirmation. The id is made once.
func TestReleaseStream(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	require.NoError(t, err)
	var (
		mu      sync.Mutex
		queries []url.Values
		send    = make(chan string, 4)
	)
	site := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/sidekick/events", r.URL.Path)
		mu.Lock()
		queries = append(queries, r.URL.Query())
		mu.Unlock()
		rw.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(rw, "retry: 15000\n\nevent: hello\ndata: {\"addon\":\"1.17.0\"}\n\n")
		rw.(http.Flusher).Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case s := <-send:
				fmt.Fprint(rw, s)
				rw.(http.Flusher).Flush()
			}
		}
	}))
	defer site.Close()
	news := make(chan struct{}, 4)
	a := &app{store: st, logger: slog.New(slog.NewTextHandler(io.Discard, nil)), siteURL: site.URL,
		releaseKick: make(chan struct{}, 1), addonNews: func(context.Context) { news <- struct{}{} }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.listenReleases(ctx)

	connected := func(n int) url.Values {
		t.Helper()
		require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(queries) >= n }, 3*time.Second, 10*time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		return queries[n-1]
	}
	q := connected(1)
	id := q.Get("id")
	require.Regexp(t, `^sk-[0-9a-f]{24}$`, id)
	require.Equal(t, id, st.Get().SiteClientID)
	require.Contains(t, []string{"ok", "staged", "off", "dev", "none"}, q.Get("state")) // as this computer's game folders have it
	require.Equal(t, version, q.Get("sidekick"))

	send <- ": ping\n\n"
	send <- "event: update\ndata: {\"addon\":\"1.17.0\"}\n\n"
	select {
	case <-news:
	case <-time.After(3 * time.Second):
		t.Fatal("no check after the update")
	}
	// A change of what Sidekick has: it connects again, with the same id.
	a.kickReleaseReport()
	q = connected(2)
	require.Equal(t, id, q.Get("id"))
	select {
	case <-news:
		t.Fatal("a check without an update")
	default:
	}
}

// The report: the oldest addon Sidekick updates, or that it has only development copies or none; switched off and a
// staged update say so.
func TestAddonReportFor(t *testing.T) {
	root := t.TempDir()
	install := func(name, v string, git bool) string {
		dir := filepath.Join(root, name)
		folder := addon.Dir(dir)
		require.NoError(t, os.MkdirAll(folder, 0o755))
		toc := "## Interface: 16001\n## Title: Chain Reaction Companion\n## Version: " + v + "\n"
		require.NoError(t, os.WriteFile(filepath.Join(folder, addon.Folder+".toc"), []byte(toc), 0o644))
		if git {
			require.NoError(t, os.MkdirAll(filepath.Join(folder, ".git"), 0o755))
		}
		return dir
	}
	newer, older, dev := install("a", "1.17.0", false), install("b", "1.16.1", false), install("c", "1.18.0", true)
	missing := filepath.Join(root, "none")
	check := func(dirs []string, off, staged bool, wantV, wantS string) {
		t.Helper()
		v, s := addonReportFor(dirs, off, staged)
		require.Equal(t, [2]string{wantV, wantS}, [2]string{v, s})
	}
	check([]string{newer, older, dev}, false, false, "1.16.1", "ok")
	check([]string{newer}, false, true, "1.17.0", "staged")
	check([]string{newer}, true, false, "1.17.0", "off")
	check([]string{dev}, false, false, "1.18.0", "dev")
	check([]string{missing}, false, false, "", "none")
	check(nil, false, false, "", "none")
}
