package flogs

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLiveStartSendsTheReport(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/live/start" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("request %s %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		if r.Header.Get("Origin") == "" {
			t.Error("no Origin header")
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"reportId":"4410"}`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}
	id, err := c.LiveStart(context.Background(), "tok", LiveStart{Title: "Chain Reaction 2026-12-10 20:58", GuildID: 58, TimeZone: "Europe/Riga"})
	if err != nil || id != 4410 {
		t.Fatalf("id %d, err %v", id, err)
	}
	if got["title"] != "Chain Reaction 2026-12-10 20:58" || got["visibility"] != "public" || got["timezone"] != "Europe/Riga" {
		t.Errorf("body %v", got)
	}
	if got["guildId"] != float64(58) || got["guild_id"] != float64(58) {
		t.Errorf("guild %v / %v", got["guildId"], got["guild_id"])
	}
	if c.ReportURL(id) != srv.URL+"/reports/4410" {
		t.Errorf("url %s", c.ReportURL(id))
	}

	// The id may also come as report.id; a personal report sends no guild.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"report":{"id":12}}`)
	}))
	defer srv2.Close()
	id, err = (&Client{BaseURL: srv2.URL}).LiveStart(context.Background(), "tok", LiveStart{Title: "x"})
	if err != nil || id != 12 {
		t.Fatalf("id %d, err %v", id, err)
	}
	if v, ok := got["guildId"]; !ok || v != nil {
		t.Errorf("personal report guildId %v (present %v)", v, ok)
	}
}

func TestLiveSegment(t *testing.T) {
	var status int
	var answer string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/live/segment" || r.URL.Query().Get("reportId") != "7" || r.URL.Query().Get("seq") != "3" {
			t.Errorf("request %s", r.URL)
		}
		if r.Header.Get("X-Live-Seq") != "3" || r.Header.Get("X-Live-Report-Id") != "7" || r.Header.Get("Content-Type") != "application/gzip" {
			t.Errorf("headers %v", r.Header)
		}
		zr, err := gzip.NewReader(r.Body)
		if err == nil {
			body, _ = io.ReadAll(zr)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = io.WriteString(zw, "12/10/2026 20:58:25.9912  SPELL_DAMAGE,x\n")
	_ = zw.Close()

	cases := []struct {
		status int
		answer string
		want   error
		ok     bool
	}{
		{http.StatusOK, `{}`, nil, true},
		{http.StatusAccepted, `{"duplicate":true}`, nil, true},
		{http.StatusConflict, `{"error":"out_of_order","expectedSeq":4}`, nil, true},
		{http.StatusConflict, `{"error":"out_of_order","expectedSeq":2}`, ErrLiveClosed, false},
		{http.StatusConflict, `{"error":"session_closed"}`, ErrLiveClosed, false},
		{http.StatusNotFound, ``, ErrLiveUnavailable, false},
		{http.StatusUnauthorized, ``, ErrUnauthorized, false},
	}
	for _, tc := range cases {
		status, answer = tc.status, tc.answer
		err := c.LiveSegment(context.Background(), "tok", 7, 3, gz.Bytes())
		if tc.ok != (err == nil) || (tc.want != nil && !errors.Is(err, tc.want)) {
			t.Errorf("%d %s: err %v", tc.status, tc.answer, err)
		}
	}
	if string(body) != "12/10/2026 20:58:25.9912  SPELL_DAMAGE,x\n" {
		t.Errorf("body %q", body)
	}
	status, answer = http.StatusBadGateway, `{"error":"down"}`
	err := c.LiveSegment(context.Background(), "tok", 7, 3, gz.Bytes())
	var siteErr *Error
	if !errors.As(err, &siteErr) || siteErr.Status != http.StatusBadGateway || !Retryable(err) {
		t.Errorf("502: %v", err)
	}
}

func TestLiveFinalizeAndHeartbeat(t *testing.T) {
	paths := map[string]int{}
	var status int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["reportId"] != float64(9) {
			t.Errorf("%s body %v", r.URL.Path, body)
		}
		paths[r.URL.Path]++
		w.WriteHeader(status)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}
	status = http.StatusOK
	if err := c.LiveHeartbeat(context.Background(), "tok", 9); err != nil {
		t.Fatal(err)
	}
	if err := c.LiveFinalize(context.Background(), "tok", 9); err != nil {
		t.Fatal(err)
	}
	status = http.StatusConflict // already finalized on the site
	if err := c.LiveFinalize(context.Background(), "tok", 9); err != nil {
		t.Fatal(err)
	}
	status = http.StatusInternalServerError
	if err := c.LiveFinalize(context.Background(), "tok", 9); err == nil {
		t.Fatal("500 finalize passed")
	}
	if paths["/api/live/heartbeat"] != 1 || paths["/api/live/finalize"] != 3 {
		t.Errorf("calls %v", paths)
	}
}

func TestSessionLiveRenewsATurnedDownToken(t *testing.T) {
	refreshes := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/desktop/refresh", func(w http.ResponseWriter, r *http.Request) {
		refreshes++
		_ = json.NewEncoder(w).Encode(Tokens{AccessToken: "fresh", RefreshToken: "r", ExpiresIn: 3600})
	})
	mux.HandleFunc("/api/live/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fresh" {
			w.WriteHeader(http.StatusUnauthorized)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	stored := `{"refresh_token":"r"}`
	s := &Session{
		Client: &Client{BaseURL: srv.URL},
		Keychain: Keychain{
			Load: func() (string, error) { return stored, nil }, Save: func(v string) error { stored = v; return nil },
			Delete: func() error { stored = ""; return nil },
		},
	}
	s.access, s.loaded = "stale", true
	s.creds = &Credentials{RefreshToken: "r"}
	s.expires = s.now().Add(1 << 40)
	if err := s.LiveHeartbeat(context.Background(), 9); err != nil {
		t.Fatal(err)
	}
	if refreshes != 1 {
		t.Errorf("refreshes %d", refreshes)
	}
}
