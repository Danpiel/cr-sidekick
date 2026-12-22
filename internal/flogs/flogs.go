// Package flogs uploads combat logs to Forever Logs (foreverlogs.gg), the log site of WoW Forever.
//
// Sign-in is the site's desktop OAuth flow, the one its own Uploader uses: the browser opens the site's authorize
// page, the site sends a one-time code back to a listener on 127.0.0.1, and the code plus the PKCE verifier buy a
// short-lived access token and a rotating refresh token. Only the refresh token is kept (in the system keychain).
//
// A log is one multipart POST to /api/upload: the gzipped log as combatLogs, plus a title, visibility, time zone
// and an optional guild. Every upload makes a new report; the site has no appending.
package flogs

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// BaseURL is the site.
const BaseURL = "https://foreverlogs.gg"

// Name is how the site calls itself.
const Name = "Forever Logs"

// MaxUpload is the largest request body the site's proxy lets through.
const MaxUpload = 100 << 20

// signInTimeout bounds the browser round trip, as the site's Uploader does.
const signInTimeout = 10 * time.Minute

// ErrUnauthorized means the sign-in is missing, expired or was revoked on the site.
var ErrUnauthorized = errors.New("not signed in to Forever Logs")

// Error is a failed request that came back from the site.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("Forever Logs answered HTTP %d: %s", e.Status, e.Message)
}

// User is the signed-in account.
type User struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

// Tokens is what a sign-in or refresh returns.
type Tokens struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresIn    int    `json:"expiresIn"`
	User         User   `json:"user"`
}

// Guild is a guild the account belongs to; a report can be filed under it.
type Guild struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Realm string `json:"realm"`
}

// Client talks to the site.
type Client struct {
	BaseURL string // "" is BaseURL
	HTTP    *http.Client
	// Version is sent with every request, so the site can tell Sidekick's uploads apart.
	Version string
}

func (c *Client) base() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return BaseURL
}

func (c *Client) httpClient(timeout time.Duration) *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: timeout}
}

// headers are sent with every request. The site sits behind an Origin check that browserless clients pass by
// naming the site itself, as its Uploader does.
func (c *Client) headers(h http.Header) {
	h.Set("Origin", c.base())
	h.Set("X-Client", "cr-sidekick")
	version := c.Version
	if version == "" {
		version = "unknown"
	}
	h.Set("X-Client-Version", version)
	h.Set("X-Client-Platform", runtime.GOOS)
}

// SignIn runs the browser sign-in: it listens on 127.0.0.1, has open show the site's authorize page, waits for the
// code and trades it for tokens. It gives up after ten minutes or when ctx ends.
func (c *Client) SignIn(ctx context.Context, open func(string)) (Tokens, error) {
	ctx, cancel := context.WithTimeout(ctx, signInTimeout)
	defer cancel()

	verifier := randomString(48)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	state := randomString(16)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Tokens{}, fmt.Errorf("listen for the sign-in: %w", err)
	}
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/callback", ln.Addr().(*net.TCPAddr).Port)

	type callback struct{ code, err string }
	got := make(chan callback, 1)
	srv := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/callback" {
				http.NotFound(w, r)
				return
			}
			q := r.URL.Query()
			cb := callback{code: q.Get("code"), err: q.Get("error")}
			switch {
			case q.Get("state") != state:
				cb = callback{err: "state_mismatch"}
			case cb.err == "" && cb.code == "":
				cb.err = "no_code"
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, callbackPage(cb.err == ""))
			select {
			case got <- cb:
			default:
			}
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutdown, done := context.WithTimeout(context.Background(), 2*time.Second)
		defer done()
		_ = srv.Shutdown(shutdown)
	}()

	params := url.Values{
		"response_type":         {"code"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"redirect_uri":          {redirectURI},
		"scope":                 {"upload"},
		"state":                 {state},
	}
	open(c.base() + "/api/auth/desktop/authorize?" + params.Encode())

	var cb callback
	select {
	case <-ctx.Done():
		return Tokens{}, ctx.Err()
	case cb = <-got:
	}
	if cb.err != "" {
		if cb.err == "access_denied" {
			return Tokens{}, ErrDenied
		}
		return Tokens{}, fmt.Errorf("sign-in failed: %s", cb.err)
	}
	return c.tokenCall(ctx, "/api/auth/desktop/token", map[string]string{
		"code":          cb.code,
		"code_verifier": verifier,
		"redirect_uri":  redirectURI,
		"device_label":  deviceLabel(c.Version),
	})
}

// ErrDenied means the sign-in was refused in the browser.
var ErrDenied = errors.New("the sign-in was refused on Forever Logs")

// Refresh trades a refresh token for new tokens. The site rotates refresh tokens: the old one stops working, so the
// caller must keep the new one before anything else. A refresh token the site no longer accepts is ErrUnauthorized.
func (c *Client) Refresh(ctx context.Context, refreshToken string) (Tokens, error) {
	if refreshToken == "" {
		return Tokens{}, ErrUnauthorized
	}
	return c.tokenCall(ctx, "/api/auth/desktop/refresh", map[string]string{"refreshToken": refreshToken})
}

// Revoke ends the sign-in on the site. It is best effort: the caller forgets the token anyway.
func (c *Client) Revoke(ctx context.Context, refreshToken string) error {
	if refreshToken == "" {
		return nil
	}
	resp, err := c.postJSON(ctx, "/api/auth/desktop/revoke", map[string]string{"refreshToken": refreshToken}, 10*time.Second)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

func (c *Client) tokenCall(ctx context.Context, path string, body map[string]string) (Tokens, error) {
	resp, err := c.postJSON(ctx, path, body, 30*time.Second)
	if err != nil {
		return Tokens{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusBadRequest {
		return Tokens{}, ErrUnauthorized
	}
	if resp.StatusCode/100 != 2 {
		return Tokens{}, responseError(resp.StatusCode, raw)
	}
	var t Tokens
	if err := json.Unmarshal(raw, &t); err != nil {
		return Tokens{}, fmt.Errorf("read Forever Logs tokens: %w", err)
	}
	if t.AccessToken == "" {
		return Tokens{}, errors.New("Forever Logs sent no access token")
	}
	return t, nil
}

func (c *Client) postJSON(ctx context.Context, path string, body any, timeout time.Duration) (*http.Response, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base()+path, strings.NewReader(string(b)))
	if err != nil {
		return nil, err
	}
	c.headers(req.Header)
	req.Header.Set("Content-Type", "application/json")
	return c.httpClient(timeout).Do(req)
}

// Guilds lists the account's guilds.
func (c *Client) Guilds(ctx context.Context, accessToken string) ([]Guild, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base()+"/api/guilds-management/my-guilds", nil)
	if err != nil {
		return nil, err
	}
	c.headers(req.Header)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := c.httpClient(30 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, ErrUnauthorized
	}
	if resp.StatusCode/100 != 2 {
		return nil, responseError(resp.StatusCode, raw)
	}
	return parseGuilds(raw)
}

// parseGuilds reads a guild list: a bare array, or one under "guilds" or "data".
func parseGuilds(raw []byte) ([]Guild, error) {
	var list []Guild
	if err := json.Unmarshal(raw, &list); err == nil {
		return list, nil
	}
	var wrapped struct {
		Guilds []Guild `json:"guilds"`
		Data   []Guild `json:"data"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, fmt.Errorf("read the guild list: %w", err)
	}
	if wrapped.Guilds != nil {
		return wrapped.Guilds, nil
	}
	return wrapped.Data, nil
}

// Upload is one log to send.
type Upload struct {
	Path string // the file
	Size int64  // how much of it to send; the client may still be writing past it
	// Name is the file name the site sees, without ".gz"; it should end in ".txt".
	Name     string
	Title    string
	Private  bool
	GuildID  int64  // 0 files the report under no guild
	TimeZone string // IANA name the log's local times are read in; "" is TimeZone()
	Fast     bool   // cheapest compression, while the game runs
}

// Result is the report an upload made.
type Result struct {
	ReportID  int64
	ReportURL string
}

// TooLargeError means the compressed log is over the site's limit.
type TooLargeError struct{ Size int64 }

func (e *TooLargeError) Error() string {
	return fmt.Sprintf("the compressed log is %.1f MB, over Forever Logs' 100 MB limit", float64(e.Size)/(1<<20))
}

// Upload gzips the log into a temporary file (the request needs its exact length, and the site refuses bodies over
// 100 MB), then posts it.
func (c *Client) Upload(ctx context.Context, accessToken string, u Upload) (Result, error) {
	if accessToken == "" {
		return Result{}, ErrUnauthorized
	}
	gz, err := compress(u.Path, u.Size, u.Fast)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = os.Remove(gz) }()
	return c.post(ctx, accessToken, u, gz)
}

func compress(path string, size int64, fast bool) (string, error) {
	src, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = src.Close() }()
	tmp, err := os.CreateTemp("", "sidekick-flogs-*.txt.gz")
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(tmp.Name())
		}
	}()
	level := gzip.DefaultCompression
	if fast {
		level = gzip.BestSpeed
	}
	zw, err := gzip.NewWriterLevel(tmp, level)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(zw, io.LimitReader(src, size))
	if err != nil {
		return "", err
	}
	if n != size {
		return "", fmt.Errorf("read %d of %d bytes of %s", n, size, path)
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	ok = true
	return tmp.Name(), nil
}

func (c *Client) post(ctx context.Context, accessToken string, u Upload, gzPath string) (Result, error) {
	info, err := os.Stat(gzPath)
	if err != nil {
		return Result{}, err
	}
	tz := u.TimeZone
	if tz == "" {
		tz = TimeZone()
	}
	visibility := "public"
	if u.Private {
		visibility = "private"
	}
	name := u.Name
	if name == "" {
		name = "WoWCombatLog.txt"
	}

	// The form is framed by hand around the file so the request has an exact Content-Length.
	boundary := "----sidekick" + randomString(12)
	var head strings.Builder
	mw := multipart.NewWriter(&head)
	if err := mw.SetBoundary(boundary); err != nil {
		return Result{}, err
	}
	fields := [][2]string{{"title", u.Title}, {"visibility", visibility}, {"timezone", tz}}
	if u.GuildID > 0 {
		fields = append(fields, [2]string{"guild_id", strconv.FormatInt(u.GuildID, 10)})
	}
	for _, f := range fields {
		if err := mw.WriteField(f[0], f[1]); err != nil {
			return Result{}, err
		}
	}
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="combatLogs"; filename="%s.gz"`, escapeQuotes(name)))
	h.Set("Content-Type", "application/octet-stream")
	if _, err := mw.CreatePart(h); err != nil {
		return Result{}, err
	}
	prefix := head.String()
	suffix := "\r\n--" + boundary + "--\r\n"
	length := int64(len(prefix)) + info.Size() + int64(len(suffix))
	if length > MaxUpload {
		return Result{}, &TooLargeError{Size: info.Size()}
	}

	f, err := os.Open(gzPath)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = f.Close() }()
	body := io.MultiReader(strings.NewReader(prefix), f, strings.NewReader(suffix))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base()+"/api/upload", body)
	if err != nil {
		return Result{}, err
	}
	req.ContentLength = length
	c.headers(req.Header)
	req.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := c.httpClient(30 * time.Minute).Do(req)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return Result{}, ErrUnauthorized
	case resp.StatusCode == http.StatusRequestEntityTooLarge:
		return Result{}, &TooLargeError{Size: info.Size()}
	case resp.StatusCode/100 != 2:
		return Result{}, responseError(resp.StatusCode, raw)
	}
	return c.result(raw)
}

// uploadResponse is the site's answer: the report, and per-file results when it validated the files.
type uploadResponse struct {
	Report struct {
		ID json.Number `json:"id"`
	} `json:"report"`
	Results []struct {
		Filename string `json:"filename"`
		Status   string `json:"status"`
		Error    string `json:"error"`
	} `json:"results"`
}

func (c *Client) result(raw []byte) (Result, error) {
	var out uploadResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return Result{}, fmt.Errorf("read the Forever Logs answer: %w", err)
	}
	var failed []string
	for _, r := range out.Results {
		if r.Status == "validation_failed" || r.Status == "failed" {
			failed = append(failed, strings.TrimSpace(r.Filename+": "+r.Error))
		}
	}
	if len(out.Results) > 0 && len(failed) == len(out.Results) {
		return Result{}, &Error{Status: http.StatusUnprocessableEntity, Message: strings.Join(failed, "; ")}
	}
	res := Result{}
	if id, err := out.Report.ID.Int64(); err == nil && id > 0 {
		res.ReportID = id
		res.ReportURL = c.base() + "/reports/" + strconv.FormatInt(id, 10)
	} else {
		res.ReportURL = c.base() + "/reports"
	}
	return res, nil
}

// Retryable reports whether the same upload may succeed later: the site is down or busy, or the network failed.
func Retryable(err error) bool {
	var e *Error
	if errors.As(err, &e) {
		return e.Status >= 500 || e.Status == http.StatusTooManyRequests || e.Status == http.StatusRequestTimeout
	}
	var tooLarge *TooLargeError
	return !errors.As(err, &tooLarge) && !errors.Is(err, ErrUnauthorized) && !errors.Is(err, context.Canceled) &&
		!errors.Is(err, os.ErrNotExist)
}

func responseError(status int, raw []byte) error {
	var body struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &body)
	msg := body.Message
	if msg == "" {
		msg = body.Error
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	return &Error{Status: status, Message: msg}
}

// TimeZone is the IANA name of this computer's time zone, which the site needs to read the log's local times. Go
// knows it on Linux (TZ, /etc/localtime); on Windows it is the fixed offset of right now, as Etc/GMT±N.
func TimeZone() string {
	if tz := os.Getenv("TZ"); tz != "" && !strings.HasPrefix(tz, ":") {
		if _, err := time.LoadLocation(tz); err == nil {
			return tz
		}
	}
	if name := systemZone(); name != "" {
		return name
	}
	return offsetZone(time.Now())
}

// offsetZone names t's offset from UTC as an IANA Etc zone; their signs are inverted (UTC+2 is Etc/GMT-2).
func offsetZone(t time.Time) string {
	_, offset := t.Zone()
	if offset == 0 || offset%3600 != 0 {
		return "UTC"
	}
	return fmt.Sprintf("Etc/GMT%+d", -offset/3600)
}

func deviceLabel(version string) string {
	platform := map[string]string{"windows": "Windows", "darwin": "macOS", "linux": "Linux"}[runtime.GOOS]
	if platform == "" {
		platform = runtime.GOOS
	}
	if version == "" {
		version = "dev"
	}
	return platform + " · CR Sidekick " + version
}

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func escapeQuotes(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}

func callbackPage(ok bool) string {
	title, text := "Signed in", "You can close this tab and go back to Sidekick."
	if !ok {
		title, text = "Sign-in failed", "Go back to Sidekick and try again."
	}
	return `<!DOCTYPE html><html><head><meta charset="utf-8"><title>CR Sidekick</title><style>` +
		`body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#141110;` +
		`color:#e8e3dc;font:15px/1.5 system-ui,'Segoe UI',sans-serif;text-align:center}` +
		`.card{padding:36px 44px;background:#1d1916;border:1px solid #2e2823;border-radius:12px}` +
		`h1{font-size:19px;margin:0 0 8px}</style></head><body><div class="card"><h1>` + html.EscapeString(title) +
		`</h1><p>` + html.EscapeString(text) + `</p></div><script>setTimeout(function(){window.close()},3000)</script>` +
		`</body></html>`
}
