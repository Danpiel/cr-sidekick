// Command virustotal sends release files to VirusTotal and writes what its antivirus engines say into the README.
//
//	VT_API_KEY=... go run ./scripts/virustotal -version 0.41.1 -readme README.md FILE...
//
// It keeps to the free key's limit of four requests a minute. Without a key it does nothing.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	startMark = "<!-- virustotal:start -->"
	endMark   = "<!-- virustotal:end -->"

	maxUpload = 32 << 20       // what /files takes; a larger file needs an upload address of its own
	fresh     = 24 * time.Hour // a known file's result older than this is asked for anew
)

func main() {
	version := flag.String("version", "", "the release the files belong to")
	readme := flag.String("readme", "README.md", "the file to write the result into")
	timeout := flag.Duration("timeout", 25*time.Minute, "how long to wait for all results")
	flag.Parse()
	key := strings.TrimSpace(os.Getenv("VT_API_KEY"))
	if key == "" {
		fmt.Println("::notice::No VT_API_KEY secret: VirusTotal is skipped.")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	c := &client{base: "https://www.virustotal.com/api/v3", key: key, pause: 16 * time.Second, backoff: time.Minute}
	if err := run(ctx, c, *version, *readme, flag.Args()); err != nil {
		fmt.Println("::error::" + err.Error())
		os.Exit(1)
	}
}

func run(ctx context.Context, c *client, version, readme string, files []string) error {
	if version == "" || len(files) == 0 {
		return errors.New("needs -version and the files to check")
	}
	old, err := os.ReadFile(readme)
	if err != nil {
		return err
	}
	if _, err := replaceBlock(string(old), ""); err != nil { // before any request is spent
		return err
	}
	reports, err := c.check(ctx, files)
	if err != nil {
		return err
	}
	for _, r := range reports {
		line := fmt.Sprintf("%s: %s, Microsoft Defender: %s", r.name, r.found(), r.microsoft())
		if len(r.hits) > 0 {
			line = "::warning::" + line
		}
		fmt.Println(line)
	}
	text, err := replaceBlock(string(old), block(version, reports))
	if err != nil {
		return err
	}
	return os.WriteFile(readme, []byte(text), 0o644)
}

// report is what VirusTotal says about one file.
type report struct {
	name, sha string
	when      time.Time
	engines   int   // those that gave a verdict
	hits      []hit // those that found something, by engine name
	ms        bool  // Microsoft is among the engines with a verdict
}

type hit struct{ engine, threat string }

func (r report) found() string {
	s := fmt.Sprintf("%d of %d", len(r.hits), r.engines)
	var names []string
	for _, h := range r.hits {
		names = append(names, h.engine+" `"+h.threat+"`")
	}
	if len(names) > 0 {
		s += ": " + strings.Join(names, ", ")
	}
	return s
}

func (r report) microsoft() string {
	for _, h := range r.hits {
		if h.engine == "Microsoft" {
			return "`" + h.threat + "`"
		}
	}
	if !r.ms {
		return "no answer"
	}
	return "clean"
}

// block is the README's text about a release.
func block(version string, reports []report) string {
	var when time.Time
	for _, r := range reports {
		if r.when.After(when) {
			when = r.when
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[VirusTotal](https://www.virustotal.com) on the Windows files of **%s**, %s:\n\n", version, when.UTC().Format(time.DateOnly))
	b.WriteString("| File and its report | Engines that found something | Microsoft Defender |\n| --- | --- | --- |\n")
	for _, r := range reports {
		fmt.Fprintf(&b, "| [%s](https://www.virustotal.com/gui/file/%s) | %s | %s |\n", r.name, r.sha, r.found(), r.microsoft())
	}
	return b.String()
}

// replaceBlock puts text between the marks.
func replaceBlock(doc, text string) (string, error) {
	i, j := strings.Index(doc, startMark), strings.Index(doc, endMark)
	if i < 0 || j < i {
		return "", fmt.Errorf("the README has no %s and %s", startMark, endMark)
	}
	return doc[:i+len(startMark)] + "\n" + text + doc[j:], nil
}

type client struct {
	base, key string
	pause     time.Duration // between two requests
	backoff   time.Duration // after "too many requests"
	last      time.Time
}

// analysis holds the fields of VirusTotal's file and analysis objects that matter here.
type analysis struct {
	Data struct {
		ID         string `json:"id"`
		Attributes struct {
			Status  string             `json:"status"`
			Date    int64              `json:"date"`
			Results map[string]verdict `json:"results"`

			LastDate    int64              `json:"last_analysis_date"`
			LastResults map[string]verdict `json:"last_analysis_results"`
		} `json:"attributes"`
	} `json:"data"`
}

type verdict struct {
	Category string `json:"category"`
	Result   string `json:"result"`
}

// check sends the files VirusTotal does not know and waits for every result.
func (c *client) check(ctx context.Context, files []string) ([]report, error) {
	reports, waiting := make([]report, len(files)), make(map[int]string)
	for i, path := range files {
		body, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		name, sha := filepath.Base(path), fmt.Sprintf("%x", sha256.Sum256(body))
		reports[i] = report{name: name, sha: sha}
		var a analysis
		known, err := c.do(ctx, http.MethodGet, "/files/"+sha, "", nil, &a)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		at := a.Data.Attributes
		if known && at.LastDate > 0 && time.Since(time.Unix(at.LastDate, 0)) < fresh {
			reports[i].fill(at.LastDate, at.LastResults)
			continue
		}
		url, kind, send := "/files/"+sha+"/analyse", "", []byte(nil)
		if !known {
			if len(body) > maxUpload {
				return nil, fmt.Errorf("%s: %d bytes, VirusTotal takes %d", name, len(body), maxUpload)
			}
			if kind, send, err = form(name, body); err != nil {
				return nil, err
			}
			url = "/files"
		}
		var started analysis
		if ok, err := c.do(ctx, http.MethodPost, url, kind, send, &started); err != nil || !ok || started.Data.ID == "" {
			return nil, fmt.Errorf("%s: VirusTotal did not take the file: %w", name, orUnknown(err))
		}
		fmt.Println(name, "is being checked")
		waiting[i] = started.Data.ID
	}
	for len(waiting) > 0 {
		for i := range files {
			id, ok := waiting[i]
			if !ok {
				continue
			}
			var a analysis
			if ok, err := c.do(ctx, http.MethodGet, "/analyses/"+id, "", nil, &a); err != nil || !ok {
				return nil, fmt.Errorf("%s: no result: %w", reports[i].name, orUnknown(err))
			}
			if a.Data.Attributes.Status == "completed" {
				reports[i].fill(a.Data.Attributes.Date, a.Data.Attributes.Results)
				delete(waiting, i)
			}
		}
	}
	return reports, nil
}

func orUnknown(err error) error {
	if err == nil {
		return errors.New("not found")
	}
	return err
}

// plain matches what an engine's or a threat's name may hold in the README: they come from outside.
var plain = regexp.MustCompile(`[^A-Za-z0-9 ._:/!()+-]+`)

func (r *report) fill(date int64, results map[string]verdict) {
	r.when = time.Unix(date, 0)
	for engine, v := range results {
		switch v.Category {
		case "malicious", "suspicious":
			threat := plain.ReplaceAllString(v.Result, "")
			if threat == "" {
				threat = v.Category
			}
			r.hits = append(r.hits, hit{plain.ReplaceAllString(engine, ""), threat})
		case "undetected", "harmless":
		default: // timed out, failed, or does not know this kind of file
			continue
		}
		r.engines++
		r.ms = r.ms || engine == "Microsoft"
	}
	slices.SortFunc(r.hits, func(a, b hit) int { return strings.Compare(a.engine, b.engine) })
}

func form(name string, body []byte) (kind string, data []byte, err error) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	part, err := w.CreateFormFile("file", name)
	if err != nil {
		return "", nil, err
	}
	if _, err := part.Write(body); err != nil {
		return "", nil, err
	}
	if err := w.Close(); err != nil {
		return "", nil, err
	}
	return w.FormDataContentType(), b.Bytes(), nil
}

// do makes one request, no sooner than pause after the one before, and again after backoff when the key's limit is
// reached or the site has trouble. It reports false for "not found".
func (c *client) do(ctx context.Context, method, path, kind string, body []byte, out any) (bool, error) {
	for try := 1; ; try++ {
		if err := sleep(ctx, time.Until(c.last.Add(c.pause))); err != nil {
			return false, err
		}
		status, data, err := c.once(ctx, method, path, kind, body)
		c.last = time.Now()
		switch {
		case err == nil && status == http.StatusNotFound:
			return false, nil
		case err == nil && status < 300:
			return true, json.Unmarshal(data, out)
		case err == nil:
			err = fmt.Errorf("VirusTotal answered %d %s", status, http.StatusText(status))
			if status != http.StatusTooManyRequests && status < 500 {
				return false, err
			}
		}
		if ctx.Err() != nil || try == 5 {
			return false, err
		}
		if err := sleep(ctx, c.backoff); err != nil {
			return false, err
		}
	}
}

func (c *client) once(ctx context.Context, method, path, kind string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("x-apikey", c.key)
	req.Header.Set("Accept", "application/json")
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	return res.StatusCode, data, err
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
