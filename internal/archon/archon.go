// Package archon drives the Archon App, Warcraft Logs' own uploader, from the outside: Warcraft Logs has no upload
// API, and its terms leave uploading to its own client. Sidekick starts that client with its command line and
// follows what it does in the client's log file.
//
// What the client gives us (read from Archon App 9.7.90, never changed by Sidekick):
//
//   - The command line works only on the launch that starts the app; a running Archon ignores a second launch's
//     arguments. --operation-name is uploadALog (with --file-path), liveLog (with --directory-path) or splitALog.
//   - The operation runs under the sign-in saved in Archon and for the game chosen there. Launched while signed
//     out, Archon waits and starts the operation right after the sign-in. Guild, region and visibility are the
//     ones last chosen in Archon unless given on the command line.
//   - Its log (archon-app-YYYY-MM-DD.NNN.log) gets "[Uploader] Starting upload-a-log operation" or "Starting live
//     log operation" with the parameters, and "Report code: <code>": for a live log as soon as the report exists,
//     for an upload once the whole file is on the site and the report is closed.
//   - The log tells the sign-in too, in its [DesktopClientUser] lines and when a new client token comes (one an
//     hour). "Clearing desktop client token on logout" is no sign-out: every new window of the app logs it.
package archon

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// BaseURL is Warcraft Logs for WoW Forever, the site Archon must be set to.
const BaseURL = "https://forever.warcraftlogs.com"

// DownloadURL is where the Archon App is published: its makers' releases.
const DownloadURL = "https://github.com/RPGLogs/Uploaders-archon/releases/latest"

// ProcessName is the client's process on Windows; every one of its Electron processes carries it.
const ProcessName = "Archon App.exe"

// ReportURL is the page of a report.
func ReportURL(code string) string { return BaseURL + "/reports/" + code }

// UploadArgs is the command line that uploads one finished log as a report.
func UploadArgs(file string) []string {
	return []string{"--operation-name", "uploadALog", "--file-path", file}
}

// LiveArgs is the command line that live logs a folder: the newest log in it goes to a report as the game writes
// it, the whole file and not only what comes after the start, so the report matches the log.
func LiveArgs(dir string) []string {
	return []string{
		"--operation-name", "liveLog", "--directory-path", dir,
		"--include-entire-file-in-report", "true", "--enable-real-time-uploading", "true",
	}
}

// Kind is what a line of Archon's log tells.
type Kind int

// The events read from Archon's log.
const (
	// Started: an upload or live log operation began, so Archon is signed in and its parser is ready.
	Started Kind = iota
	// Report: the report's code. Live: the report exists. Upload: the file is on the site.
	Report
	// Failed: the uploader logged an error.
	Failed
	// SignedIn: Archon has a Warcraft Logs account in hand.
	SignedIn
	// SignedOut: the user signed out, or Archon started or was left without an account.
	SignedOut
)

// Event is one thing Archon's log told.
type Event struct {
	Kind Kind
	// Live tells a live log operation from an upload (Started only).
	Live bool
	// BaseURL is the site the operation goes to (Started only; "" when the log did not say).
	BaseURL string
	// Code is the report's code (Report only).
	Code string
	// Text is the error as logged (Failed only).
	Text string
}

// Mark is a place in Archon's log: a file and how much of it was read.
type Mark struct {
	File   string
	Offset int64
}

var logName = regexp.MustCompile(`^archon-app-\d{4}-\d{2}-\d{2}\.\d+\.log$`)

// logFiles are the main instance's log files in dirs, oldest first (the names sort by date, then by part).
func logFiles(dirs []string) []string {
	var out []string
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() && logName.MatchString(e.Name()) {
				out = append(out, filepath.Join(dir, e.Name()))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return filepath.Base(out[i]) < filepath.Base(out[j]) })
	return out
}

// End is where Archon's log ends now: what a launch writes comes after it.
func End(dirs []string) Mark {
	files := logFiles(dirs)
	if len(files) == 0 {
		return Mark{}
	}
	last := files[len(files)-1]
	fi, err := os.Stat(last)
	if err != nil {
		return Mark{File: last}
	}
	return Mark{File: last, Offset: fi.Size()}
}

// maxRead bounds one read of a log file; Archon's log is small, and a longer tail is read on the next call.
const maxRead = 4 << 20

// Read returns what Archon logged after from, and the mark to continue from. Only whole lines are read.
func Read(dirs []string, from Mark) ([]Event, Mark) {
	var events []Event
	next := from
	var p parser
	for _, file := range logFiles(dirs) {
		name, fromName := filepath.Base(file), filepath.Base(from.File)
		if from.File != "" && name < fromName {
			continue
		}
		offset := int64(0)
		if name == fromName {
			offset = from.Offset
		}
		data, err := readFrom(file, offset)
		if err != nil {
			continue
		}
		// A line still being written stays for the next read.
		end := strings.LastIndexByte(data, '\n') + 1
		for _, line := range strings.Split(data[:end], "\n") {
			p.line(strings.TrimRight(line, "\r"), &events)
		}
		next = Mark{File: file, Offset: offset + int64(end)}
	}
	p.flush(&events)
	return events, next
}

func readFrom(path string, offset int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if offset > fi.Size() { // the file was replaced by a shorter one
		offset = 0
	}
	n := min(fi.Size()-offset, maxRead)
	buf := make([]byte, n)
	read, err := f.ReadAt(buf, offset)
	if err != nil && read == 0 && n > 0 {
		return "", err
	}
	return string(buf[:read]), nil
}

var (
	reportCode = regexp.MustCompile(`Report code: ([A-Za-z0-9]+)`)
	baseURL    = regexp.MustCompile(`baseUrl["']?\s*:\s*["']?(https?://[^"'\s,}]+)`)
	// entryStart is how a log entry begins: "[2026-12-17T20:01:02.123Z] [info] ...". Other lines continue the
	// entry before them, as the parameters of a started operation do.
	entryStart = regexp.MustCompile(`^\[\d{4}-\d{2}-\d{2}[T ][^\]]*\] \[(\w+)\]`)
)

// signIn reads the lines about Archon's account.
func signIn(line string) (Kind, bool) {
	if strings.Contains(line, "[ArchonAuth] Received new desktop client token") {
		return SignedIn, true
	}
	_, rest, ok := strings.Cut(line, "[DesktopClientUser] ")
	if !ok {
		return 0, false
	}
	word, _, _ := strings.Cut(rest, " ")
	switch word {
	case "login-success", "refresh-success":
		return SignedIn, true
	case "logout-success", "logout-failed", "login-failed", "login-idle":
		return SignedOut, true
	case "autologin": // at the app's start; with the automatic sign-in on, the lines after it tell how it went
		return SignedOut, strings.Contains(rest, `"autoLogInEnabled":false`)
	}
	return 0, false
}

// parser turns log lines into events. A started operation's parameters may follow on later lines, so its event
// waits until the next entry begins.
type parser struct {
	started *Event
}

func (p *parser) flush(events *[]Event) {
	if p.started != nil {
		*events = append(*events, *p.started)
		p.started = nil
	}
}

func (p *parser) line(line string, events *[]Event) {
	m := entryStart.FindStringSubmatch(line)
	if m == nil {
		if p.started != nil && p.started.BaseURL == "" {
			if u := baseURL.FindStringSubmatch(line); u != nil {
				p.started.BaseURL = u[1]
			}
		}
		return
	}
	p.flush(events)
	if kind, ok := signIn(line); ok {
		*events = append(*events, Event{Kind: kind})
		return
	}
	level := strings.ToLower(m[1])
	switch {
	case strings.Contains(line, "[Uploader] Starting upload-a-log operation"),
		strings.Contains(line, "[Uploader] Starting live log operation"):
		ev := Event{Kind: Started, Live: strings.Contains(line, "live log")}
		if u := baseURL.FindStringSubmatch(line); u != nil {
			ev.BaseURL = u[1]
		}
		p.started = &ev
	case reportCode.MatchString(line):
		*events = append(*events, Event{Kind: Report, Code: reportCode.FindStringSubmatch(line)[1]})
	case level == "error" && (strings.Contains(line, "[Uploader]") || strings.Contains(line, "[UploaderParser]")):
		text := line[len(m[0]):]
		*events = append(*events, Event{Kind: Failed, Text: strings.TrimSpace(text)})
	}
}

// IsForever reports whether a started operation goes to Warcraft Logs for WoW Forever. A log that named no site
// is taken on trust.
func (e Event) IsForever() bool {
	return e.BaseURL == "" || strings.Contains(e.BaseURL, "forever.warcraftlogs.com")
}
