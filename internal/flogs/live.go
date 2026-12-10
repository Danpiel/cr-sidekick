package flogs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// Live upload: the site keeps a report open while the game writes the log, and the client sends the new lines
// every few seconds as gzipped segments numbered 1, 2, 3… The site rebuilds the report from the bytes it has when
// the client finalizes it. This is the contract of the site's own Uploader (its api.js and session.js, 0.1.58).

// ErrLiveUnavailable means the site has no live upload (it answers 404 or 405 on the live routes).
var ErrLiveUnavailable = errors.New("Forever Logs has no live upload")

// ErrLiveClosed means the live report no longer takes segments: it was finalized or expired on the site.
var ErrLiveClosed = errors.New("the live report is closed on Forever Logs")

// LiveStart describes the report a live upload opens.
type LiveStart struct {
	Title    string
	Private  bool
	GuildID  int64  // 0: a personal report
	TimeZone string // IANA name the log's local times are read in; "" is TimeZone()
}

// ReportURL is the page of a report.
func (c *Client) ReportURL(id int64) string {
	return c.base() + "/reports/" + strconv.FormatInt(id, 10)
}

// LiveStart opens a live report and returns its id.
func (c *Client) LiveStart(ctx context.Context, accessToken string, s LiveStart) (int64, error) {
	tz := s.TimeZone
	if tz == "" {
		tz = TimeZone()
	}
	visibility := "public"
	if s.Private {
		visibility = "private"
	}
	var guild any // null for a personal report
	if s.GuildID > 0 {
		guild = s.GuildID
	}
	body, err := json.Marshal(map[string]any{
		"title": s.Title, "visibility": visibility, "timezone": tz, "realm": nil,
		// Both spellings, as the Uploader sends them: the live route reads guildId, older servers guild_id.
		"guildId": guild, "guild_id": guild,
	})
	if err != nil {
		return 0, err
	}
	status, raw, err := c.liveCall(ctx, accessToken, "/api/live/start", "application/json", body, nil, 30*time.Second)
	if err != nil {
		return 0, err
	}
	if status/100 != 2 {
		return 0, responseError(status, raw)
	}
	var out struct {
		ReportID any `json:"reportId"`
		Report   struct {
			ID any `json:"id"`
		} `json:"report"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return 0, fmt.Errorf("read the live report: %w", err)
	}
	id := int64Of(out.ReportID)
	if id <= 0 {
		id = int64Of(out.Report.ID)
	}
	if id <= 0 {
		return 0, errors.New("Forever Logs sent no live report id")
	}
	return id, nil
}

// LiveSegment sends segment seq of a live report: gz is the gzipped log lines. The site takes segments strictly in
// order and ignores one it already has, so a retry sends the same seq with the same bytes.
func (c *Client) LiveSegment(ctx context.Context, accessToken string, reportID, seq int64, gz []byte) error {
	q := "?reportId=" + strconv.FormatInt(reportID, 10) + "&seq=" + strconv.FormatInt(seq, 10)
	h := http.Header{}
	h.Set("X-Live-Report-Id", strconv.FormatInt(reportID, 10))
	h.Set("X-Live-Seq", strconv.FormatInt(seq, 10))
	status, raw, err := c.liveCall(ctx, accessToken, "/api/live/segment"+q, "application/gzip", gz, h, time.Minute)
	if err != nil {
		return err
	}
	if status/100 == 2 {
		return nil
	}
	if status == http.StatusConflict {
		var body struct {
			Error       string `json:"error"`
			ExpectedSeq any    `json:"expectedSeq"`
		}
		_ = json.Unmarshal(raw, &body)
		if body.Error == "out_of_order" && int64Of(body.ExpectedSeq) > seq {
			return nil // the site has this segment already
		}
		return fmt.Errorf("%w: %v", ErrLiveClosed, responseError(status, raw))
	}
	return responseError(status, raw)
}

// LiveHeartbeat tells the site the live report is still being written.
func (c *Client) LiveHeartbeat(ctx context.Context, accessToken string, reportID int64) error {
	body, _ := json.Marshal(map[string]int64{"reportId": reportID})
	status, raw, err := c.liveCall(ctx, accessToken, "/api/live/heartbeat", "application/json", body, nil, 10*time.Second)
	if err != nil {
		return err
	}
	if status/100 != 2 {
		return responseError(status, raw)
	}
	return nil
}

// LiveFinalize closes a live report; the site rebuilds it from every segment it took. A report the site already
// closed is not an error.
func (c *Client) LiveFinalize(ctx context.Context, accessToken string, reportID int64) error {
	body, _ := json.Marshal(map[string]int64{"reportId": reportID})
	status, raw, err := c.liveCall(ctx, accessToken, "/api/live/finalize", "application/json", body, nil, time.Minute)
	if err != nil {
		return err
	}
	if status/100 != 2 && status != http.StatusConflict {
		return responseError(status, raw)
	}
	return nil
}

// liveCall posts to a live route. 401 is ErrUnauthorized and a missing route ErrLiveUnavailable; any other answer
// is returned for the caller to read.
func (c *Client) liveCall(ctx context.Context, accessToken, path, contentType string, body []byte, extra http.Header, timeout time.Duration) (int, []byte, error) {
	if accessToken == "" {
		return 0, nil, ErrUnauthorized
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base()+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	c.headers(req.Header)
	for k, v := range extra {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := c.httpClient(timeout).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return 0, nil, ErrUnauthorized
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return 0, nil, ErrLiveUnavailable
	}
	return resp.StatusCode, raw, nil
}

// int64Of reads an id the site may send as a number or a string.
func int64Of(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case string:
		i, _ := strconv.ParseInt(n, 10, 64)
		return i
	}
	return 0
}

// The Session versions fetch a current access token and renew it once if the site turns it down.

// LiveStart opens a live report.
func (s *Session) LiveStart(ctx context.Context, start LiveStart) (int64, error) {
	var id int64
	err := s.withToken(ctx, func(token string) (err error) {
		id, err = s.Client.LiveStart(ctx, token, start)
		return err
	})
	return id, err
}

// LiveSegment sends one segment of a live report.
func (s *Session) LiveSegment(ctx context.Context, reportID, seq int64, gz []byte) error {
	return s.withToken(ctx, func(token string) error { return s.Client.LiveSegment(ctx, token, reportID, seq, gz) })
}

// LiveHeartbeat keeps a live report open.
func (s *Session) LiveHeartbeat(ctx context.Context, reportID int64) error {
	return s.withToken(ctx, func(token string) error { return s.Client.LiveHeartbeat(ctx, token, reportID) })
}

// LiveFinalize closes a live report.
func (s *Session) LiveFinalize(ctx context.Context, reportID int64) error {
	return s.withToken(ctx, func(token string) error { return s.Client.LiveFinalize(ctx, token, reportID) })
}

// ReportURL is the page of a report.
func (s *Session) ReportURL(id int64) string { return s.Client.ReportURL(id) }

func (s *Session) withToken(ctx context.Context, call func(token string) error) error {
	token, err := s.AccessToken(ctx, false)
	if err != nil {
		return err
	}
	err = call(token)
	if errors.Is(err, ErrUnauthorized) {
		if token, err = s.AccessToken(ctx, true); err != nil {
			return err
		}
		err = call(token)
	}
	return err
}
