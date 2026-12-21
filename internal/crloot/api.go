package crloot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// MaxAwardsPerRequest is the most awards one POST /api/loot/awards takes.
const MaxAwardsPerRequest = 200

const maxResponseBytes = 16 << 20

var (
	// ErrUnauthorized is a 401: the token was revoked or is unknown.
	ErrUnauthorized = errors.New("cr loot: token rejected")
	// ErrForbidden is a 403: the token's owner is no longer an officer.
	ErrForbidden = errors.New("cr loot: not an officer")
	// errBadResponse is a 2xx answer Sidekick cannot read.
	errBadResponse = errors.New("cr loot: unreadable answer")
)

// HTTPError is any other unexpected status.
type HTTPError struct {
	Status  int
	Code    string
	Message string
}

func (e *HTTPError) Error() string {
	detail := e.Code
	if e.Message != "" {
		detail = strings.TrimSpace(e.Code + " " + e.Message)
	}
	if detail == "" {
		return fmt.Sprintf("cr loot: HTTP %d", e.Status)
	}
	return fmt.Sprintf("cr loot: HTTP %d: %s", e.Status, detail)
}

// Me is GET /api/sidekick/me. Member is a guild member who is not an officer (sites before it say officer or
// nothing): their Sidekick reads the raids and reserves and uploads game data only.
type Me struct {
	Name    string `json:"name"`
	Officer bool   `json:"officer"`
	Member  bool   `json:"member"`
	Role    string `json:"role"`
	Guild   string `json:"guild"`
}

// Result is the site's answer for one uploaded award.
type Result struct {
	UID    string `json:"uid"`
	Status string `json:"status"`
	Raid   int64  `json:"raid"`
	Error  string `json:"error"`
}

// Final reports whether the site has answered for this version of the award:
// accepted in any way, or rejected for good.
func (r Result) Final() bool {
	switch r.Status {
	case "added", "updated", "exists", "deleted", "rejected":
		return true
	}
	return false
}

type api struct {
	base      string
	token     string
	userAgent string
	http      *http.Client
}

func (c *api) do(ctx context.Context, method, path string, body []byte, header http.Header) (*http.Response, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return nil, nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, nil, err
	}
	return resp, data, nil
}

func statusError(resp *http.Response, body []byte) error {
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusForbidden:
		return ErrForbidden
	}
	var e struct {
		Error   string `json:"error"`
		Message string `json:"message"`
		Reason  string `json:"reason"` // the game data API's word for it
	}
	_ = json.Unmarshal(body, &e)
	if e.Message == "" {
		e.Message = e.Reason
	}
	return &HTTPError{Status: resp.StatusCode, Code: e.Error, Message: e.Message}
}

func (c *api) me(ctx context.Context) (Me, error) {
	resp, body, err := c.do(ctx, http.MethodGet, "/api/sidekick/me", nil, nil)
	if err != nil {
		return Me{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return Me{}, statusError(resp, body)
	}
	var out Me
	if err := json.Unmarshal(body, &out); err != nil {
		return Me{}, fmt.Errorf("%w: %v", errBadResponse, err)
	}
	return out, nil
}

// revoke succeeds when the token is gone, including a 401 for one the site
// had already forgotten.
func (c *api) revoke(ctx context.Context) error {
	resp, body, err := c.do(ctx, http.MethodPost, "/api/sidekick/revoke", nil, nil)
	if err != nil {
		return err
	}
	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusUnauthorized:
		return nil
	}
	return statusError(resp, body)
}

// sync fetches the reserves. With an etag, a 304 returns notModified.
func (c *api) sync(ctx context.Context, etag string) (out *SyncResponse, newETag string, notModified bool, err error) {
	header := http.Header{}
	if etag != "" {
		header.Set("If-None-Match", etag)
	}
	resp, body, err := c.do(ctx, http.MethodGet, "/api/loot/sync", nil, header)
	if err != nil {
		return nil, "", false, err
	}
	switch resp.StatusCode {
	case http.StatusNotModified:
		return nil, etag, true, nil
	case http.StatusOK:
	default:
		return nil, "", false, statusError(resp, body)
	}
	out = &SyncResponse{}
	if err := json.Unmarshal(body, out); err != nil {
		return nil, "", false, fmt.Errorf("%w: %v", errBadResponse, err)
	}
	if out.Version != 1 {
		return nil, "", false, fmt.Errorf("%w: sync version %d", errBadResponse, out.Version)
	}
	return out, resp.Header.Get("ETag"), false, nil
}

// postJSON posts body as JSON and decodes a 200 answer into out.
func (c *api) postJSON(ctx context.Context, path string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	header := http.Header{}
	header.Set("Content-Type", "application/json")
	resp, answer, err := c.do(ctx, http.MethodPost, path, data, header)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return statusError(resp, answer)
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return fmt.Errorf("%w: %v", errBadResponse, err)
	}
	return nil
}

// postGzipped posts a gzipped JSON body (Content-Encoding: gzip) and decodes a
// 200 answer into out.
func (c *api) postGzipped(ctx context.Context, path string, gz []byte, out any) error {
	header := http.Header{}
	header.Set("Content-Type", "application/json")
	header.Set("Content-Encoding", "gzip")
	resp, answer, err := c.do(ctx, http.MethodPost, path, gz, header)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return statusError(resp, answer)
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return fmt.Errorf("%w: %v", errBadResponse, err)
	}
	return nil
}

// withTimeout is c with at least d for a whole request, for uploads larger
// than the client's timeout allows on a slow line.
func (c *api) withTimeout(d time.Duration) *api {
	if c.http.Timeout == 0 || c.http.Timeout >= d {
		return c
	}
	client := *c.http
	client.Timeout = d
	out := *c
	out.http = &client
	return &out
}

func (c *api) postAwards(ctx context.Context, awards []Award) ([]Result, error) {
	if len(awards) > MaxAwardsPerRequest {
		return nil, fmt.Errorf("cr loot: %d awards in one request", len(awards))
	}
	var out struct {
		Results []Result `json:"results"`
	}
	err := c.postJSON(ctx, "/api/loot/awards", struct {
		Awards []Award `json:"awards"`
	}{awards}, &out)
	return out.Results, err
}

// errWrongGuild reports the site's 422 wrong_guild: the request's guild is
// not the site's.
func errWrongGuild(err error) bool {
	var httpErr *HTTPError
	return errors.As(err, &httpErr) && httpErr.Code == "wrong_guild"
}

// guildFinal reports whether the site answered for good for one roster event
// or bank log entry.
func guildFinal(status string) bool {
	switch status {
	case "added", "merged", "exists", "updated", "rejected":
		return true
	}
	return false
}

type rosterRequest struct {
	Guild  string        `json:"guild"`
	Events []RosterEvent `json:"events"`
}

func (c *api) postRoster(ctx context.Context, req rosterRequest) ([]Result, error) {
	if len(req.Events) > MaxGuildEntriesPerRequest {
		return nil, fmt.Errorf("cr guild: %d roster events in one request", len(req.Events))
	}
	var out struct {
		Results []Result `json:"results"`
	}
	err := c.postJSON(ctx, "/api/guild/roster", req, &out)
	return out.Results, err
}

type bankRequest struct {
	Guild string         `json:"guild"`
	At    int64          `json:"at"`
	Money int64          `json:"money"`
	Tabs  []BankTab      `json:"tabs"`
	Log   []BankLogEntry `json:"log"`
}

type bankAnswer struct {
	Tabs    string   `json:"tabs"`
	Results []Result `json:"results"`
}

func (c *api) postBank(ctx context.Context, req bankRequest) (bankAnswer, error) {
	if len(req.Log) > MaxGuildEntriesPerRequest {
		return bankAnswer{}, fmt.Errorf("cr guild: %d bank log entries in one request", len(req.Log))
	}
	var out bankAnswer
	err := c.postJSON(ctx, "/api/guild/bank", req, &out)
	return out, err
}

type calendarRequest struct {
	Guild  string          `json:"guild"`
	At     int64           `json:"at"`
	From   int64           `json:"from"`
	To     int64           `json:"to"`
	Events []CalendarEvent `json:"events"`
}

type calendarAnswer struct {
	Status string `json:"status"`
	Events int    `json:"events"`
}

func (c *api) postCalendar(ctx context.Context, req calendarRequest) (calendarAnswer, error) {
	if len(req.Events) > MaxGuildEntriesPerRequest {
		return calendarAnswer{}, fmt.Errorf("cr guild: %d calendar events in one request", len(req.Events))
	}
	var out calendarAnswer
	err := c.postJSON(ctx, "/api/guild/calendar", req, &out)
	return out, err
}
