package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const page = "# App\n\n" + startMark + "\nold\n" + endMark + "\n\nrest\n"

func files(t *testing.T, names ...string) (readme string, paths, shas []string) {
	t.Helper()
	dir := t.TempDir()
	readme = filepath.Join(dir, "README.md")
	require.NoError(t, os.WriteFile(readme, []byte(page), 0o600))
	for _, n := range names {
		p := filepath.Join(dir, n)
		require.NoError(t, os.WriteFile(p, []byte("body of "+n), 0o600))
		paths, shas = append(paths, p), append(shas, fmt.Sprintf("%x", sha256.Sum256([]byte("body of "+n))))
	}
	return readme, paths, shas
}

func serve(t *testing.T, h http.HandlerFunc) *client {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return &client{base: s.URL, key: "k", pause: time.Millisecond, backoff: time.Millisecond}
}

func TestANewFileIsSentAndAKnownOneOnlyRead(t *testing.T) {
	t.Parallel()
	readme, paths, shas := files(t, "Setup.exe", "app.exe")
	now, polls, busy := time.Now().Unix(), 0, true
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-apikey") != "k" {
			t.Error("no key")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /files/" + shas[0]:
			if busy { // the key's limit is reached once
				busy = false
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case "POST /files":
			f, h, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			body, _ := io.ReadAll(f)
			if h.Filename != "Setup.exe" || string(body) != "body of Setup.exe" {
				t.Errorf("sent %q as %q", body, h.Filename)
			}
			_, _ = io.WriteString(w, `{"data":{"id":"job="}}`)
		case "GET /analyses/job=":
			if polls++; polls < 3 {
				_, _ = io.WriteString(w, `{"data":{"attributes":{"status":"queued"}}}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"data":{"attributes":{"status":"completed","date":%d,"results":{
				"Microsoft":{"category":"malicious","result":"Trojan:Win32/Bearfoos.A!ml"},
				"Beta":{"category":"suspicious","result":"x|y`+"`"+`[z](http://e)"},
				"Gamma":{"category":"undetected","result":null},
				"Slow":{"category":"timeout","result":null}}}}}`, now)
		case "GET /files/" + shas[1]:
			_, _ = fmt.Fprintf(w, `{"data":{"attributes":{"last_analysis_date":%d,"last_analysis_results":{
				"Microsoft":{"category":"undetected"},"Gamma":{"category":"harmless"}}}}}`, now)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	})
	require.NoError(t, run(context.Background(), c, "1.2.3", readme, paths))
	got, err := os.ReadFile(readme)
	require.NoError(t, err)
	want := "# App\n\n" + startMark + "\n" +
		"[VirusTotal](https://www.virustotal.com) on the Windows files of **1.2.3**, " + time.Unix(now, 0).UTC().Format(time.DateOnly) + ":\n\n" +
		"| File and its report | Engines that found something | Microsoft Defender |\n| --- | --- | --- |\n" +
		"| [Setup.exe](https://www.virustotal.com/gui/file/" + shas[0] + ") | 2 of 3: Beta `xyz(http://e)`, Microsoft `Trojan:Win32/Bearfoos.A!ml` | `Trojan:Win32/Bearfoos.A!ml` |\n" +
		"| [app.exe](https://www.virustotal.com/gui/file/" + shas[1] + ") | 0 of 2 | clean |\n" +
		endMark + "\n\nrest\n"
	require.Equal(t, want, string(got))
}

func TestAnOldResultIsAskedForAnew(t *testing.T) {
	t.Parallel()
	readme, paths, shas := files(t, "app.exe")
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /files/" + shas[0]:
			_, _ = io.WriteString(w, `{"data":{"attributes":{"last_analysis_date":1000,"last_analysis_results":{"Microsoft":{"category":"malicious","result":"old"}}}}}`)
		case "POST /files/" + shas[0] + "/analyse":
			_, _ = io.WriteString(w, `{"data":{"id":"again"}}`)
		case "GET /analyses/again":
			_, _ = io.WriteString(w, `{"data":{"attributes":{"status":"completed","date":2000000000,"results":{"Gamma":{"category":"undetected"}}}}}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	})
	require.NoError(t, run(context.Background(), c, "1.2.3", readme, paths))
	got, _ := os.ReadFile(readme)
	require.Contains(t, string(got), "| 0 of 1 | no answer |")
}

func TestAFailureLeavesTheReadme(t *testing.T) {
	t.Parallel()
	readme, paths, _ := files(t, "app.exe")
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests} {
		requests := 0
		c := serve(t, func(w http.ResponseWriter, _ *http.Request) { requests++; w.WriteHeader(status) })
		err := run(context.Background(), c, "1.2.3", readme, paths)
		require.ErrorContains(t, err, fmt.Sprint(status))
		require.NotContains(t, err.Error(), "k\"")
		require.LessOrEqual(t, requests, 5)
		got, _ := os.ReadFile(readme)
		require.Equal(t, page, string(got))
	}
}

func TestNoRequestIsSpentWithoutAPlaceForTheResult(t *testing.T) {
	t.Parallel()
	readme, paths, _ := files(t, "app.exe")
	require.NoError(t, os.WriteFile(readme, []byte("no marks"), 0o600))
	c := serve(t, func(http.ResponseWriter, *http.Request) { t.Error("asked VirusTotal") })
	require.ErrorContains(t, run(context.Background(), c, "1.2.3", readme, paths), "virustotal:start")
}

func TestTheProjectsReadmeHasThePlace(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../../README.md")
	require.NoError(t, err)
	_, err = replaceBlock(string(b), "")
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(b), startMark))
}
