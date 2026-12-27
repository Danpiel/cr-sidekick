package archon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

func TestArgs(t *testing.T) {
	assert.Equal(t, []string{"--operation-name", "uploadALog", "--file-path", `E:\Logs\WoWCombatLog-121726_200102.txt`},
		UploadArgs(`E:\Logs\WoWCombatLog-121726_200102.txt`))
	live := LiveArgs(`E:\Logs`)
	assert.Equal(t, []string{"--operation-name", "liveLog", "--directory-path", `E:\Logs`}, live[:4])
	assert.Contains(t, live, "--include-entire-file-in-report")
	assert.Contains(t, live, "--enable-real-time-uploading")
}

func TestReadFollowsTheLogFromTheMark(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "archon-app-2026-12-17.000.log")
	write(t, first, "[2026-12-17T19:00:00.000Z] [info] Report code: OLDcode1\n")
	write(t, filepath.Join(dir, "archon-app-2026-12-17.secondary-190000-12.log"), "[2026-12-17T19:00:00.000Z] [info] Report code: Other\n")
	mark := End([]string{dir})
	assert.Equal(t, first, mark.File)

	f, err := os.OpenFile(first, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString("[2026-12-17T20:00:00.000Z] [info] [Uploader] Starting upload-a-log operation {\n" +
		"  parameters: {\n    baseUrl: 'https://forever.warcraftlogs.com',\n    filePath: 'E:\\\\x.txt'\n  }\n}\n" +
		"[2026-12-17T20:00:01.000Z] [info] [Uploader] Reading file: x.txt (10 bytes)\n" +
		"[2026-12-17T20:00:05.000Z] [info] Report code: aBc123XY")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	events, next := Read([]string{dir}, mark)
	require.Len(t, events, 1, "the unfinished last line waits")
	assert.Equal(t, Event{Kind: Started, BaseURL: "https://forever.warcraftlogs.com"}, events[0])
	assert.True(t, events[0].IsForever())

	// The line is finished, and the log moves on to its next part.
	f, _ = os.OpenFile(first, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("\n")
	f.Close()
	write(t, filepath.Join(dir, "archon-app-2026-12-17.001.log"),
		"[2026-12-17T20:01:00.000Z] [error] [Uploader] report creation returned a non-success HTTP response { status: 401 }\n")
	events, next = Read([]string{dir}, next)
	require.Len(t, events, 2)
	assert.Equal(t, Event{Kind: Report, Code: "aBc123XY"}, events[0])
	assert.Equal(t, Failed, events[1].Kind)
	assert.Contains(t, events[1].Text, "non-success HTTP response")

	events, _ = Read([]string{dir}, next)
	assert.Empty(t, events)
}

func TestStartedTellsLiveAndTheSite(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "archon-app-2026-12-17.000.log"),
		`[2026-12-17T20:00:00.000Z] [info] [Uploader] Starting live log operation {"parameters":{"baseUrl":"https://www.warcraftlogs.com","directoryPath":"E:\\Logs"}}`+"\n")
	events, _ := Read([]string{dir}, Mark{})
	require.Len(t, events, 1)
	assert.True(t, events[0].Live)
	assert.False(t, events[0].IsForever())
	assert.True(t, Event{Kind: Started}.IsForever(), "a log that names no site is taken on trust")
}

func TestEndOfNoLog(t *testing.T) {
	assert.Equal(t, Mark{}, End([]string{t.TempDir(), filepath.Join(t.TempDir(), "missing")}))
	events, mark := Read(nil, Mark{})
	assert.Empty(t, events)
	assert.Equal(t, Mark{}, mark)
}

// The lines are Archon App 9.7.121's.
func TestTheLogTellsTheSignIn(t *testing.T) {
	const at = "[2026-12-26T00:21:55.000Z] [info]  "
	for line, want := range map[string][]Event{
		`[DesktopClientUser] login-success {"source":"login","gameVersionId":"warcraft-forever","userId":1}`: {{Kind: SignedIn}},
		`[DesktopClientUser] refresh-success {"source":"refresh-user","userId":1}`:                           {{Kind: SignedIn}},
		`[ArchonAuth] Received new desktop client token`:                                                     {{Kind: SignedIn}},
		`[DesktopClientUser] logout-success {"source":"logout"}`:                                             {{Kind: SignedOut}},
		`[DesktopClientUser] login-failed {"source":"login"}`:                                                {{Kind: SignedOut}},
		`[DesktopClientUser] login-idle {"source":"base-url-change"}`:                                        {{Kind: SignedOut}},
		`[DesktopClientUser] autologin {"source":"attempt-autologin","autoLogInEnabled":false}`:              {{Kind: SignedOut}},
		`[DesktopClientUser] autologin {"source":"attempt-autologin","autoLogInEnabled":true}`:               nil,
		`[DesktopClientUser] login-request {"source":"login","hasEmail":true,"hasPassword":true}`:            nil,
		// A new window logs this while the account stays signed in.
		`[ArchonAuth] Clearing desktop client token on logout`: nil,
	} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "archon-app-2026-12-26.000.log"), at+line+"\n")
		events, _ := Read([]string{dir}, Mark{})
		assert.Equal(t, want, events, line)
	}
}
