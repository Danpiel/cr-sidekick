package crloot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// deviceSite answers the two device-flow endpoints. tokenAnswers are served
// in turn, the last one repeating.
type deviceSite struct {
	srv *httptest.Server

	mu           sync.Mutex
	deviceForms  []url.Values
	tokenForms   []url.Values
	tokenAnswers []func(http.ResponseWriter)
}

func newDeviceSite(t *testing.T, answers ...func(http.ResponseWriter)) *deviceSite {
	d := &deviceSite{tokenAnswers: answers}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/sidekick/device", func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		d.mu.Lock()
		d.deviceForms = append(d.deviceForms, r.PostForm)
		d.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"device_code": "dev-code", "user_code": "ABCD-EFGH",
			"verification_uri":          "https://cr.danpiel.net/sidekick",
			"verification_uri_complete": "https://cr.danpiel.net/sidekick?code=ABCD-EFGH",
			"expires_in":                600, "interval": 1,
		})
	})
	mux.HandleFunc("POST /api/sidekick/token", func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		d.mu.Lock()
		d.tokenForms = append(d.tokenForms, r.PostForm)
		answer := d.tokenAnswers[min(len(d.tokenForms), len(d.tokenAnswers))-1]
		d.mu.Unlock()
		answer(w)
	})
	mux.HandleFunc("GET /api/sidekick/me", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, Me{Name: "Данпиэль", Officer: true})
	})
	d.srv = httptest.NewServer(mux)
	t.Cleanup(d.srv.Close)
	return d
}

func tokenError(code string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { writeJSON(w, http.StatusBadRequest, map[string]string{"error": code}) }
}

func tokenOK(w http.ResponseWriter) {
	writeJSON(w, http.StatusOK, map[string]string{"access_token": "crs_new", "token_type": "Bearer", "name": "Данпиэль"})
}

func TestConnectDeviceFlow(t *testing.T) {
	t.Parallel()
	site := newDeviceSite(t, tokenError("authorization_pending"), tokenOK)
	keys := &fakeKeychain{}
	n := &notes{}
	svc := New(Config{Server: site.srv.URL, Keychain: keys.keychain(), Notify: n.notify, DeviceName: "Gaming PC"})
	require.Equal(t, StateDisconnected, svc.Status().State)

	var opened []string
	var whileOpen Status
	svc.Connect(context.Background(), func(u string) {
		opened = append(opened, u)
		whileOpen = svc.Status()
	})

	require.Equal(t, []string{"https://cr.danpiel.net/sidekick?code=ABCD-EFGH"}, opened)
	require.Equal(t, StatePairing, whileOpen.State)
	require.Equal(t, "ABCD-EFGH", whileOpen.Code)
	require.Equal(t, "Code ABCD-EFGH: confirm it in the browser…", whileOpen.Label())
	require.Len(t, site.deviceForms, 1)
	require.Equal(t, "cr-sidekick", site.deviceForms[0].Get("client_id"))
	require.Equal(t, "Gaming PC", site.deviceForms[0].Get("name"))
	require.Len(t, site.tokenForms, 2)
	for _, form := range site.tokenForms {
		require.Equal(t, "urn:ietf:params:oauth:grant-type:device_code", form.Get("grant_type"))
		require.Equal(t, "dev-code", form.Get("device_code"))
		require.Equal(t, "cr-sidekick", form.Get("client_id"))
	}

	var saved Credentials
	require.NoError(t, json.Unmarshal([]byte(keys.get()), &saved))
	require.Equal(t, Credentials{Server: site.srv.URL, Token: "crs_new", Name: "Данпиэль"}, saved)
	require.Equal(t, "Connected: Данпиэль", svc.Status().Label())
	require.Equal(t, []Notice{{Kind: NoticeConnected, Detail: "Данпиэль"}}, n.all())

	// A restart finds the sign-in in the keychain.
	again := New(Config{Server: site.srv.URL, Keychain: keys.keychain()})
	require.Equal(t, StateConnected, again.Status().State)
}

func TestConnectOutcomes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		answer func(http.ResponseWriter)
		reason string
		label  string
		notice string
	}{
		{"denied", tokenError("access_denied"), ReasonDenied, "Connection denied", NoticeConnectDenied},
		{"expired", tokenError("expired_token"), ReasonExpired, "The code expired, connect again", NoticeConnectExpired},
		{"invalid grant", tokenError("invalid_grant"), ReasonExpired, "The code expired, connect again", NoticeConnectExpired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			site := newDeviceSite(t, tc.answer)
			keys := &fakeKeychain{}
			n := &notes{}
			svc := New(Config{Server: site.srv.URL, Keychain: keys.keychain(), Notify: n.notify})
			svc.Connect(context.Background(), func(string) {})
			st := svc.Status()
			require.Equal(t, StateDisconnected, st.State)
			require.Equal(t, tc.reason, st.Message)
			require.Equal(t, tc.label, st.Label())
			require.Equal(t, []Notice{{Kind: tc.notice}}, n.all())
			require.Empty(t, keys.get())
		})
	}
}

func TestConnectCanceled(t *testing.T) {
	t.Parallel()
	site := newDeviceSite(t, tokenError("authorization_pending"))
	keys := &fakeKeychain{}
	n := &notes{}
	svc := New(Config{Server: site.srv.URL, Keychain: keys.keychain(), Notify: n.notify})
	svc.Connect(context.Background(), func(string) { svc.CancelConnect() })
	require.Equal(t, ReasonCanceled, svc.Status().Message)
	require.Equal(t, "Connection canceled", svc.Status().Label())
	require.Empty(t, n.all())
	require.Empty(t, keys.get())
}

func TestConnectUnreachable(t *testing.T) {
	t.Parallel()
	site := newDeviceSite(t, tokenOK)
	site.srv.Close()
	n := &notes{}
	svc := New(Config{Server: site.srv.URL, Keychain: (&fakeKeychain{}).keychain(), Notify: n.notify})
	opened := false
	svc.Connect(context.Background(), func(string) { opened = true })
	require.False(t, opened)
	host := strings.TrimPrefix(site.srv.URL, "http://")
	require.Equal(t, ReasonOffline, svc.Status().Message)
	require.Equal(t, "No connection to the site", svc.Status().Label())
	require.Equal(t, []Notice{{Kind: NoticeConnectFailed, Detail: host}}, n.all())
}
