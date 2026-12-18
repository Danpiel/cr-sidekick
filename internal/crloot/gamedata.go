package crloot

// The game data upload (docs/cr-gamedata.md): Chain Reaction Companion records what players see of WoW Forever (loot,
// creatures, encounters, vendors, trainers, quest givers and turn-ins, recipes, items) in
// ChainReactionCompanionGameData, in buckets per client build, locale and realm. Sidekick sends every bucket whole,
// as JSON, to POST /api/gamedata; the site stages it for the LibForever* data libraries.

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Danpiel/cr-sidekick/internal/addon"
	"github.com/Danpiel/cr-sidekick/internal/wowdir"
)

// gameDataGlobal is the addon's SavedVariables global of game data, in the same file as ChronicleCompanionForeverDB.
const gameDataGlobal = "ChainReactionCompanionGameData"

// gameDataKeyPrefix keys the game data buckets in the ledger, apart from every other upload's keys:
// "gamedata:<account>|<build>|<locale>|<realm>|<portal>". The value is "<sha256> <unix>": the hash of the body the
// site last answered for (200, 413 or 422) and when.
const gameDataKeyPrefix = "gamedata:"

const (
	// GameDataEvery is the least time between two uploads of the same bucket.
	GameDataEvery = 10 * time.Minute
	// gameDataRetry is how long Sidekick waits after the site answered 404: it has no game data API yet.
	gameDataRetry = time.Hour
	// gameDataTimeout bounds one upload: a bucket may be megabytes on a slow line.
	gameDataTimeout = 5 * time.Minute
	// The site's limits: a larger body is answered 413, so it is not sent.
	maxGameDataGzip = 8 << 20
	maxGameDataJSON = 64 << 20
)

// gameDataProduct is WoW Forever's product in .build.info and .flavor.info: the only one whose data is sent.
const gameDataProduct = "wowf"

// WoW Forever's interface numbers (select(4, GetBuildInfo())).
const (
	foreverInterfaceMin = 16000
	foreverInterfaceMax = 16999
)

// gameInstall is what one WoW Forever install adds to each of its buckets.
type gameInstall struct {
	dir     string
	version string // the client's version, from .build.info
	addon   string // the addon's version, from its toc; "" when unknown
}

// env identifies what a file's buckets were made with: a change makes them again.
func (in *gameInstall) env() string {
	if in == nil {
		return ""
	}
	return in.dir + "|" + in.version + "|" + in.addon
}

// gameBucket is one bucket of one SavedVariables file, ready to send.
type gameBucket struct {
	key                  string // the ledger key
	build, locale, realm string
	sha                  string // hex SHA-256 of the JSON body as sent
	gz                   []byte // the JSON body, gzipped; nil when too large to send
	size                 int    // the JSON body's length
}

// gameAccount names the contributor of an account of an install without naming the account: the first 16 hex digits
// of SHA-256 of "<installDir>|<account>". On Windows, where the file system ignores case, both are lower-cased, so
// the same folder typed differently stays one contributor.
func gameAccount(installDir, account string) string {
	id := filepath.Clean(installDir) + "|" + account
	if runtime.GOOS == "windows" {
		id = strings.ToLower(id)
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:8])
}

// gameAccountOf is the account of a SavedVariables file:
// <installDir>/WTF/Account/<account>/SavedVariables/<file>.
func gameAccountOf(installDir, path string) string {
	return gameAccount(installDir, filepath.Base(filepath.Dir(filepath.Dir(path))))
}

// parseBuild reads a WoW version "1.60.1.71542".
func parseBuild(s string) ([4]int64, bool) {
	var out [4]int64
	parts := strings.Split(s, ".")
	if len(parts) != len(out) {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil || n < 0 || p == "" || p[0] == '+' {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// gameBuildGate is gate 2 of docs/cr-gamedata.md for one bucket: why a bucket recorded on build cannot be sent from
// an install of version, "" when it can. A bucket must come from the install's major version and not be newer than
// the install (the game never ran a newer client there).
func gameBuildGate(build, version string, iface int64) string {
	b, ok := parseBuild(build)
	if !ok {
		return "the bucket's build is not a version like 1.60.1.71542"
	}
	v, ok := parseBuild(version)
	if !ok {
		return "the install's version is not a version like 1.60.1.71542"
	}
	if b[0] != v[0] {
		return "the bucket is of another major version than the install"
	}
	if slices.Compare(b[:], v[:]) > 0 {
		return "the bucket's build is newer than the install's version"
	}
	if iface < foreverInterfaceMin || iface > foreverInterfaceMax {
		return "the bucket's interface is not WoW Forever's"
	}
	return ""
}

// gameSkip is a bucket that is not sent, and why, for the log.
type gameSkip struct {
	build, locale, realm string
	reason               string
}

// gameBuckets turns ChainReactionCompanionGameData into one request body per bucket (docs/cr-gamedata.md, "Sidekick
// to the site"): the bucket's values that are not tables go into "bucket", its tables into "datasets". A bucket the
// install's version does not allow, or with nothing recorded yet, is left out; skipped says why for the first. old
// are the file's buckets of the last read: a bucket whose body is the same keeps its gzipped copy.
func gameBuckets(gd *Table, in gameInstall, account string, old []gameBucket) (out []gameBucket, skipped []gameSkip) {
	if gd == nil {
		return nil, nil
	}
	format := luaInt(gd.Get("format"))
	previous := make(map[string]gameBucket, len(old))
	for _, b := range old {
		previous[b.key] = b
	}
	for _, bucket := range tableList(gd.Get("buckets")) {
		build, locale, realm := luaText(bucket.Get("build")), luaText(bucket.Get("locale")), luaText(bucket.Get("realm"))
		if format < 1 {
			skipped = append(skipped, gameSkip{build, locale, realm, "the game data has no format"})
			continue
		}
		if reason := gameBuildGate(build, in.version, luaInt(bucket.Get("interface"))); reason != "" {
			skipped = append(skipped, gameSkip{build, locale, realm, reason})
			continue
		}
		if !gameRecorded(bucket) {
			continue
		}
		body := gameBody(format, account, in, bucket)
		sum := sha256.Sum256(body)
		b := gameBucket{
			key:   gameDataKeyPrefix + strings.Join([]string{account, build, locale, realm, luaText(bucket.Get("portal"))}, "|"),
			build: build, locale: locale, realm: realm, sha: hex.EncodeToString(sum[:]), size: len(body),
		}
		switch prev, ok := previous[b.key]; {
		case ok && prev.sha == b.sha:
			b.gz = prev.gz
		case len(body) > maxGameDataJSON:
			skipped = append(skipped, gameSkip{build, locale, realm, fmt.Sprintf("%d bytes of JSON, over the site's limit", len(body))})
		default:
			b.gz = gzipBytes(body)
			if len(b.gz) > maxGameDataGzip {
				skipped = append(skipped, gameSkip{build, locale, realm, fmt.Sprintf("%d bytes gzipped, over the site's limit", len(b.gz))})
				b.gz = nil
			}
		}
		out = append(out, b)
	}
	return out, skipped
}

// gameRecorded reports whether a bucket holds a record: a dataset table that is not empty.
func gameRecorded(bucket *Table) bool {
	for _, e := range bucket.entries {
		if t, ok := e.val.(*Table); ok && t.count() > 0 {
			return true
		}
	}
	return false
}

// gameBody is the JSON of POST /api/gamedata for one bucket, compact, its objects' keys sorted, so the same data is
// always the same bytes (WoW writes a table's keys in no fixed order).
func gameBody(format int64, account string, in gameInstall, bucket *Table) []byte {
	b := make([]byte, 0, 64<<10)
	b = append(b, `{"format":`...)
	b = strconv.AppendInt(b, format, 10)
	b = append(b, `,"account":`...)
	b = appendJSONString(b, account)
	b = append(b, `,"install":{"product":`...)
	b = appendJSONString(b, gameDataProduct)
	b = append(b, `,"version":`...)
	b = appendJSONString(b, in.version)
	b = append(b, `},"addon":`...)
	b = appendJSONString(b, in.addon)
	entries := sortedEntries(bucket)
	for _, part := range []struct {
		name   string
		tables bool
	}{{`,"bucket":{`, false}, {`},"datasets":{`, true}} {
		b = append(b, part.name...)
		first := true
		for _, e := range entries {
			if _, isTable := e.val.(*Table); isTable != part.tables {
				continue
			}
			if !first {
				b = append(b, ',')
			}
			first = false
			b = appendJSONKey(b, e.key)
			b = append(b, ':')
			b = appendLuaJSON(b, e.val)
		}
	}
	return append(b, "}}"...)
}

// appendLuaJSON writes a decoded Lua value as JSON: a table whose keys are exactly 1..n (n ≥ 1) is an array, any
// other table an object whose keys are strings (a number as Lua writes it, so [2589] is "2589") in a fixed order
// (numbers by value, then false and true, then strings); NaN and infinities are null. An empty table is {}.
func appendLuaJSON(b []byte, v any) []byte {
	switch x := v.(type) {
	case bool:
		if x {
			return append(b, "true"...)
		}
		return append(b, "false"...)
	case float64:
		return appendJSONNumber(b, x)
	case string:
		return appendJSONString(b, x)
	case *Table:
		if n := x.Len(); n > 0 && n == len(x.entries) {
			b = append(b, '[')
			for i := 1; i <= n; i++ {
				if i > 1 {
					b = append(b, ',')
				}
				if e := x.entries[i-1]; e.key == float64(i) { // a list is written in order
					b = appendLuaJSON(b, e.val)
				} else {
					b = appendLuaJSON(b, x.Get(i))
				}
			}
			return append(b, ']')
		}
		b = append(b, '{')
		for i, e := range sortedEntries(x) {
			if i > 0 {
				b = append(b, ',')
			}
			b = appendJSONKey(b, e.key)
			b = append(b, ':')
			b = appendLuaJSON(b, e.val)
		}
		return append(b, '}')
	}
	return append(b, "null"...)
}

// sortedEntries are a table's entries in the order of the JSON: numbers by value, then booleans, then strings.
func sortedEntries(t *Table) []luaEntry {
	if slices.IsSortedFunc(t.entries, compareLuaEntries) {
		return t.entries
	}
	out := slices.Clone(t.entries)
	slices.SortFunc(out, compareLuaEntries)
	return out
}

func compareLuaEntries(a, b luaEntry) int { return compareLuaKeys(a.key, b.key) }

func luaKeyRank(k any) int {
	switch k.(type) {
	case float64:
		return 0
	case bool:
		return 1
	}
	return 2
}

func compareLuaKeys(a, b any) int {
	if ra, rb := luaKeyRank(a), luaKeyRank(b); ra != rb {
		return ra - rb
	}
	switch x := a.(type) {
	case float64:
		return cmp.Compare(x, b.(float64))
	case bool:
		y := b.(bool)
		switch {
		case x == y:
			return 0
		case !x:
			return -1
		}
		return 1
	case string:
		return strings.Compare(x, b.(string))
	}
	return 0
}

// appendJSONKey writes a table key as a JSON object key.
func appendJSONKey(b []byte, k any) []byte {
	switch x := k.(type) {
	case string:
		return appendJSONString(b, x)
	case float64:
		b = append(b, '"')
		b = appendJSONNumber(b, x)
		return append(b, '"')
	case bool:
		if x {
			return append(b, `"true"`...)
		}
		return append(b, `"false"`...)
	}
	return append(b, `""`...)
}

// appendJSONNumber writes a number as encoding/json does, whole numbers without a fraction; NaN and infinities,
// which JSON lacks, are null.
func appendJSONNumber(b []byte, f float64) []byte {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return append(b, "null"...)
	}
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.AppendInt(b, int64(f), 10)
	}
	format := byte('f')
	if abs := math.Abs(f); abs != 0 && (abs < 1e-6 || abs >= 1e21) {
		format = 'e'
	}
	b = strconv.AppendFloat(b, f, format, -1, 64)
	if format == 'e' { // 1e-07 as 1e-7
		if n := len(b); n >= 4 && b[n-4] == 'e' && b[n-3] == '-' && b[n-2] == '0' {
			b[n-2] = b[n-1]
			b = b[:n-1]
		}
	}
	return b
}

// appendJSONString writes s as a JSON string; bytes that are not UTF-8 become U+FFFD, as with encoding/json.
func appendJSONString(b []byte, s string) []byte {
	const hexDigits = "0123456789abcdef"
	b = append(b, '"')
	start := 0
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			if c >= 0x20 && c != '"' && c != '\\' {
				i++
				continue
			}
			b = append(b, s[start:i]...)
			switch c {
			case '"', '\\':
				b = append(b, '\\', c)
			case '\n':
				b = append(b, '\\', 'n')
			case '\r':
				b = append(b, '\\', 'r')
			case '\t':
				b = append(b, '\\', 't')
			default:
				b = append(b, '\\', 'u', '0', '0', hexDigits[c>>4], hexDigits[c&0xf])
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b = append(b, s[start:i]...)
			b = append(b, `\ufffd`...)
			i += size
			start = i
			continue
		}
		i += size
	}
	b = append(b, s[start:]...)
	return append(b, '"')
}

func gzipBytes(body []byte) []byte {
	var buf bytes.Buffer
	buf.Grow(len(body)/8 + 64)
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(body) // a bytes.Buffer does not fail
	_ = zw.Close()
	return buf.Bytes()
}

// gameInstallOf is gate 2's other half: the install's game data is read only when it is WoW Forever's (product wowf
// in .flavor.info and .build.info); nil otherwise, which is logged once per folder.
func (s *Service) gameInstallOf(dir string) *gameInstall {
	version, ok := wowdir.ForeverVersion(dir)
	if !ok {
		s.logGameOnce("install:"+dir, "game data: not a WoW Forever client (no wowf product with a version in .flavor.info and .build.info); its game data is not sent",
			"install", dir)
		return nil
	}
	in := &gameInstall{dir: dir, version: version}
	if a, ok := addon.Find(dir); ok {
		in.addon = a.Version
	}
	return in
}

// logGameOnce logs a game data notice once per key and run, as the files are read again at every change.
func (s *Service) logGameOnce(key, msg string, args ...any) {
	if s.gameLogged[key] {
		return
	}
	if s.gameLogged == nil {
		s.gameLogged = map[string]bool{}
	}
	s.gameLogged[key] = true
	s.cfg.Logger.Info(msg, args...)
}

// readGameData makes a file's buckets from its decoded game data.
func (s *Service) readGameData(path string, gd *Table, in *gameInstall, old []gameBucket) []gameBucket {
	if in == nil || gd == nil {
		return nil
	}
	buckets, skipped := gameBuckets(gd, *in, gameAccountOf(in.dir, path), old)
	for _, sk := range skipped {
		s.logGameOnce(strings.Join([]string{"skip", path, sk.build, sk.locale, sk.realm, sk.reason, in.version}, "|"),
			"game data bucket not sent", "path", path, "build", sk.build, "locale", sk.locale, "realm", sk.realm,
			"install_version", in.version, "reason", sk.reason)
	}
	return buckets
}

// mergeGameData collects every file's buckets; their keys name the account, so files never share one.
func mergeGameData(files map[string]*savedFile) map[string]gameBucket {
	out := map[string]gameBucket{}
	for _, f := range files {
		for _, b := range f.game {
			out[b.key] = b
		}
	}
	return out
}

// gameLedger reads a bucket's ledger value.
func gameLedger(v string) (sum string, at time.Time) {
	sum, unix, _ := strings.Cut(v, " ")
	if n, err := strconv.ParseInt(unix, 10, 64); err == nil && n > 0 {
		at = time.Unix(n, 0)
	}
	return sum, at
}

func gameLedgerValue(sum string, at time.Time) string {
	return sum + " " + strconv.FormatInt(at.Unix(), 10)
}

// forgetGameData drops the buckets no file has any more (the addon keeps six).
func forgetGameData(sent map[string]string, scan savedScan) bool {
	dirty := false
	for key := range sent {
		if !strings.HasPrefix(key, gameDataKeyPrefix) {
			continue
		}
		if _, ok := scan.game[key]; !ok {
			delete(sent, key)
			dirty = true
		}
	}
	return dirty
}

// gameDataAnswer is the site's 200 answer to POST /api/gamedata.
type gameDataAnswer struct {
	Status  string `json:"status"` // stored or unchanged
	Records int    `json:"records"`
	Dropped int    `json:"dropped"`
}

func (c *api) postGameData(ctx context.Context, gz []byte) (gameDataAnswer, error) {
	var out gameDataAnswer
	err := c.postGzipped(ctx, "/api/gamedata", gz, &out)
	return out, err
}

// syncGameData sends the buckets whose body differs from the one the site last answered for, each at most once every
// GameDataEvery. 401 and 403 end the pass; a site without the API (404) is asked again an hour later, and is not an
// error. A bucket the site refuses (422) or finds too large (413) waits until it changes.
func (s *Service) syncGameData(ctx context.Context, c *api, scan savedScan, pr *passResult) error {
	if !scan.ran {
		return nil
	}
	sent := s.loadSent()
	if scan.complete && forgetGameData(sent, scan) {
		s.saveSent()
	}
	now := s.cfg.Now()
	if now.Before(s.gameRetry) {
		return nil
	}
	long := c.withTimeout(gameDataTimeout)
	stored, records := 0, 0
	for _, key := range sortedKeys(scan.game) {
		b := scan.game[key]
		sum, at := gameLedger(sent[key])
		if sum == b.sha || b.gz == nil {
			continue // the site has it, or it is too large (logged when read)
		}
		if tried := s.gameTried[key]; tried.After(at) {
			at = tried
		}
		if !at.IsZero() && now.Sub(at) < GameDataEvery {
			continue
		}
		if s.gameTried == nil {
			s.gameTried = map[string]time.Time{}
		}
		s.gameTried[key] = now
		ans, err := long.postGameData(ctx, b.gz)
		var httpErr *HTTPError
		switch {
		case err == nil:
			pr.ok(FeatureGameData)
			sent[key] = gameLedgerValue(b.sha, now)
			s.saveSent()
			if ans.Status == "stored" {
				stored++
				records += ans.Records
			}
			s.gameMissing = false
			s.cfg.Logger.Info("uploaded game data", "build", b.build, "locale", b.locale, "realm", b.realm, "status", ans.Status,
				"records", ans.Records, "dropped", ans.Dropped, "bytes", b.size, "gzipped", len(b.gz))
			continue
		case authError(err):
			return err
		case errors.As(err, &httpErr) && httpErr.Status == http.StatusNotFound:
			pr.ok(FeatureGameData) // not a failure: an earlier one no longer shows
			s.gameRetry = now.Add(gameDataRetry)
			if !s.gameMissing {
				s.gameMissing = true
				s.cfg.Logger.Warn("the site has no game data API yet; trying again in an hour", "err", err)
			}
			return nil
		case errors.As(err, &httpErr) && (httpErr.Status == http.StatusUnprocessableEntity || httpErr.Status == http.StatusRequestEntityTooLarge):
			pr.ok(FeatureGameData)
			sent[key] = gameLedgerValue(b.sha, now)
			s.saveSent()
			s.cfg.Logger.Warn("the site refused a game data bucket; it goes again once it changes", "build", b.build, "locale", b.locale,
				"realm", b.realm, "status", httpErr.Status, "error", httpErr.Code, "reason", httpErr.Message, "bytes", b.size, "gzipped", len(b.gz))
			continue
		}
		s.cfg.Logger.Warn("game data upload", "build", b.build, "locale", b.locale, "realm", b.realm, "err", err)
		pr.fail(FeatureGameData, s.reason(err))
		break // the next bucket would meet the same trouble; each waits GameDataEvery
	}
	if stored > 0 {
		pr.moved(FeatureGameData, records, NoteGameDataUploaded)
	}
	return nil
}
