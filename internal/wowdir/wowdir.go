// Package wowdir locates supported World of Warcraft installs, their combat
// logs, and the Chronicle tenant selected by realmlist.wtf.
package wowdir

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/logformat"
	"github.com/Danpiel/cr-sidekick/internal/tenant"
)

var (
	// ErrNotFound is returned when no supported WoW install can be found at a path.
	ErrNotFound = errors.New("no supported World of Warcraft install found")
	// ErrUnsupportedRealm means the folder is WoW, but its realmlist is not mapped.
	ErrUnsupportedRealm = errors.New("unsupported WoW realmlist")
)

// UnsupportedRealmError identifies a realmlist that Sidekick cannot route yet.
type UnsupportedRealmError struct {
	Host string
}

func (e *UnsupportedRealmError) Error() string {
	return fmt.Sprintf("%s: %s", ErrUnsupportedRealm, e.Host)
}
func (e *UnsupportedRealmError) Unwrap() error { return ErrUnsupportedRealm }

// Install is one independently configured WoW client.
type Install struct {
	// Flavor is a display label, either the Blizzard flavor folder or realm name.
	Flavor string
	// Dir is the folder containing the game executable.
	Dir string
	// LogDir is retained for compatibility and is the primary log directory.
	LogDir string
	// LogGlobs are combat-log filename patterns for this client.
	LogGlobs []string
	// BaseURL is the Chronicle tenant that receives this client's logs.
	BaseURL string
	// Realmlist is the normalized host read from realmlist.wtf, when present.
	Realmlist string
	// DetectedLogFormat is Sidekick's best local guess for the Chronicle parser.
	DetectedLogFormat logformat.LogFormat
}

func foreverInstall(dir string) Install {
	logDir := filepath.Join(dir, "Logs")
	install := Install{
		Flavor:            filepath.Base(dir),
		Dir:               dir,
		LogDir:            logDir,
		LogGlobs:          WoWCombatLogGlobs(dir),
		BaseURL:           tenant.ForeverBaseURL,
		DetectedLogFormat: detectedLogFormat(dir),
	}
	if install.DetectedLogFormat == logformat.LogFormatHermesproxy1142Cc {
		if host := readHermesProxyServer(dir); host != "" {
			if realm, ok := tenant.ForRealm(host); ok {
				install.Flavor = realm.Name
				install.BaseURL = realm.BaseURL
				install.Realmlist = host
			}
		}
	}
	return install
}

func legacyInstall(dir, host string, realm tenant.Realm) Install {
	logDir := filepath.Join(dir, "Logs")
	return Install{
		Flavor:            realm.Name,
		Dir:               dir,
		LogDir:            logDir,
		LogGlobs:          append(WoWCombatLogGlobs(dir), ChronicleCustomLogGlobs(dir)...),
		BaseURL:           realm.BaseURL,
		Realmlist:         host,
		DetectedLogFormat: realm.LogFormat,
	}
}

// WoWCombatLogGlobs returns the standard Blizzard combat-log paths for an install.
func WoWCombatLogGlobs(dir string) []string {
	logDir := filepath.Join(dir, "Logs")
	return []string{
		filepath.Join(logDir, "WoWCombatLog.txt"),
		filepath.Join(logDir, "WoWCombatLog-*.txt"),
	}
}

// ChronicleCustomLogGlobs returns ChronicleCompanion's per-character 1.12a logs.
func ChronicleCustomLogGlobs(dir string) []string {
	return []string{filepath.Join(dir, "CustomData", "Chronicle_*.txt")}
}

const classic1142Build = "1.14.2.42597"

// foreverProduct is WoW Forever's Blizzard product code.
const foreverProduct = "wowf"

// flavorProduct reads the product code from a Blizzard flavor folder's
// .flavor.info (its second line: wowf, wow, wow_classic, wow_classic_era,
// wow_beta, wowt, w3, …). ok is false without the file; product is "" when
// the file names none.
func flavorProduct(dir string) (product string, ok bool) {
	body, err := os.ReadFile(filepath.Join(dir, ".flavor.info"))
	if err != nil {
		return "", false
	}
	lines := strings.Split(string(body), "\n")
	if len(lines) > 1 {
		product = strings.TrimSpace(lines[1])
	}
	return product, true
}

// ForeverVersion is the version of the WoW Forever client in a flavor folder,
// such as "1.60.1.71542": the folder's .flavor.info must name the product wowf,
// and .build.info (in the folder or, as Battle.net installs it, in its parent)
// gives the Version of its active wowf row. ok is false when the folder is not
// WoW Forever's or its version cannot be read.
func ForeverVersion(dir string) (version string, ok bool) {
	if product, _ := flavorProduct(dir); product != foreverProduct {
		return "", false
	}
	for _, buildInfo := range []string{
		filepath.Join(dir, ".build.info"),
		filepath.Join(filepath.Dir(dir), ".build.info"),
	} {
		f, err := os.Open(buildInfo)
		if err != nil {
			continue
		}
		version = readBuildInfoProductVersion(f, foreverProduct)
		_ = f.Close()
		if version != "" {
			return version, true
		}
	}
	return "", false
}

// readBuildInfoProductVersion returns the Version of the active row of
// .build.info whose Product is product; "" when there is none, or the file
// names no products.
func readBuildInfoProductVersion(r io.Reader, product string) string {
	scanner := bufio.NewScanner(r)
	var header bool
	activeIndex, versionIndex, productIndex := -1, -1, -1
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Split(line, "|")
		if !header {
			header = true
			for i, field := range fields {
				switch strings.TrimSpace(strings.SplitN(field, "!", 2)[0]) {
				case "Active":
					activeIndex = i
				case "Version":
					versionIndex = i
				case "Product":
					productIndex = i
				}
			}
			if versionIndex < 0 || productIndex < 0 {
				return ""
			}
			continue
		}
		if versionIndex >= len(fields) || productIndex >= len(fields) || strings.TrimSpace(fields[productIndex]) != product {
			continue
		}
		if activeIndex >= 0 && (activeIndex >= len(fields) || strings.TrimSpace(fields[activeIndex]) != "1") {
			continue
		}
		if version := strings.TrimSpace(fields[versionIndex]); version != "" {
			return version
		}
	}
	return ""
}

func detectedLogFormat(dir string) logformat.LogFormat {
	// Forever identifies itself as wowf even when its directory is renamed.
	// Check the product before shared .build.info, which may describe another client.
	if product, _ := flavorProduct(dir); product == foreverProduct {
		return logformat.LogFormatV22Cleu
	}
	for _, buildInfo := range []string{
		filepath.Join(dir, ".build.info"),
		filepath.Join(filepath.Dir(dir), ".build.info"),
	} {
		f, err := os.Open(buildInfo)
		if err != nil {
			continue
		}
		version := readBuildInfoVersion(f)
		_ = f.Close()
		if version == classic1142Build {
			return logformat.LogFormatHermesproxy1142Cc
		}
	}
	return ""
}

var hermesServerPattern = regexp.MustCompile(`(?i)<add\s+key=["']ServerAddress["']\s+value=["']([^"']+)["']`)

func readHermesProxyServer(dir string) string {
	parent := filepath.Dir(dir)
	grandparent := filepath.Dir(parent)
	paths := []string{
		filepath.Join(dir, "HermesProxy.config"),
		filepath.Join(parent, "HermesProxy.config"),
		filepath.Join(parent, "Hermes", "HermesProxy.config"),
		filepath.Join(grandparent, "Hermes", "HermesProxy.config"),
	}
	for _, path := range paths {
		body, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		match := hermesServerPattern.FindSubmatch(body)
		if len(match) != 2 {
			continue
		}
		host := strings.TrimSpace(string(match[1]))
		if colon := strings.LastIndex(host, ":"); colon > 0 {
			host = host[:colon]
		}
		return strings.TrimSuffix(strings.ToLower(host), ".")
	}
	return ""
}

// readBuildInfoVersion returns the active product version, preferring
// wow_classic_era when a Blizzard installation contains multiple products.
func readBuildInfoVersion(r io.Reader) string {
	scanner := bufio.NewScanner(r)
	var columns []string
	activeIndex, versionIndex, productIndex := -1, -1, -1
	first := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Split(line, "|")
		if columns == nil {
			columns = make([]string, len(fields))
			for i, field := range fields {
				columns[i] = strings.TrimSpace(strings.SplitN(field, "!", 2)[0])
				switch columns[i] {
				case "Active":
					activeIndex = i
				case "Version":
					versionIndex = i
				case "Product":
					productIndex = i
				}
			}
			continue
		}
		if versionIndex < 0 || versionIndex >= len(fields) {
			continue
		}
		if activeIndex >= 0 && (activeIndex >= len(fields) || strings.TrimSpace(fields[activeIndex]) != "1") {
			continue
		}
		version := strings.TrimSpace(fields[versionIndex])
		if productIndex >= 0 && productIndex < len(fields) && strings.TrimSpace(fields[productIndex]) == "wow_classic_era" {
			return version
		}
		if first == "" {
			first = version
		}
	}
	return first
}

// StandardRoots lists the places WoW is commonly installed on this OS. On
// Windows it adds what the system knows: Blizzard's registry keys, the
// uninstall entries, Battle.net's product.db, the folders of running Wow*.exe
// and the usual folders on every fixed drive. Only existing folders of those
// are listed; nothing is scanned deeply. The Windows part is cached for
// platformRootsTTL, since callers ask often.
func StandardRoots() []string {
	roots := append(commonRoots(), cachedPlatformRoots()...)
	return dedupeRoots(roots)
}

// platformRootsTTL bounds how stale the cached platform roots may be.
const platformRootsTTL = time.Minute

var platformCache struct {
	sync.Mutex
	at    time.Time
	roots []string
}

func cachedPlatformRoots() []string {
	platformCache.Lock()
	defer platformCache.Unlock()
	if platformCache.at.IsZero() || time.Since(platformCache.at) > platformRootsTTL {
		platformCache.roots, platformCache.at = platformRoots(), time.Now()
	}
	return append([]string(nil), platformCache.roots...)
}

// dedupeRoots cleans the roots and drops repeats (case-insensitively on
// Windows), keeping the first.
func dedupeRoots(roots []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, root := range roots {
		if root == "" {
			continue
		}
		root = filepath.Clean(root)
		if key := dirKey(root); !seen[key] {
			seen[key] = true
			out = append(out, root)
		}
	}
	return out
}

// dirKey is the identity of a folder path: case-insensitive on Windows.
func dirKey(dir string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(filepath.Clean(dir))
	}
	return filepath.Clean(dir)
}

// withParent returns a folder and its parent: an install path may name a
// flavor folder (…\_forever_) or the folder holding the flavors. A drive or
// file system root is never added as a parent.
func withParent(dir string) []string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	dir = filepath.Clean(dir)
	if parent := filepath.Dir(dir); parent != dir && filepath.Dir(parent) != parent {
		return []string{dir, parent}
	}
	return []string{dir}
}

func commonRoots() []string {
	home, _ := os.UserHomeDir()
	var roots []string
	switch runtime.GOOS {
	case "darwin":
		roots = append(roots, "/Applications/World of Warcraft")
		if home != "" {
			roots = append(roots, filepath.Join(home, "Applications", "World of Warcraft"))
		}
	case "windows":
		for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
			if p := os.Getenv(env); p != "" {
				roots = append(roots, filepath.Join(p, "World of Warcraft"))
			}
		}
		// The same folders on the other drives are platformRoots': it asks each drive's type first, as a drive letter
		// of a network share that is away holds every access for many seconds.
		roots = append(roots,
			`C:\Program Files (x86)\World of Warcraft`,
			`C:\Program Files\World of Warcraft`,
			`C:\Games\World of Warcraft`,
		)
	default:
		if home == "" {
			break
		}
		roots = append(roots,
			filepath.Join(home, ".wine", "drive_c", "Program Files (x86)", "World of Warcraft"),
			filepath.Join(home, "Games", "world-of-warcraft"),
		)
		for _, pattern := range []string{
			filepath.Join(home, "Games", "*", "drive_c", "Program Files (x86)", "World of Warcraft"),
			filepath.Join(home, ".local", "share", "lutris", "runners", "wine", "*", "drive_c", "Program Files (x86)", "World of Warcraft"),
			filepath.Join(home, ".local", "share", "bottles", "bottles", "*", "drive_c", "Program Files (x86)", "World of Warcraft"),
		} {
			matches, _ := filepath.Glob(pattern)
			roots = append(roots, matches...)
		}
	}
	return roots
}

// Detect scans install roots for Blizzard flavor folders and legacy clients.
func Detect(roots []string, _ tenant.Layout) []Install {
	var out []Install
	seen := map[string]bool{}
	for _, root := range roots {
		for _, inst := range scan(root) {
			if key := dirKey(inst.Dir); !seen[key] {
				seen[key] = true
				out = append(out, inst)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dir < out[j].Dir })
	return out
}

// Resolve normalizes a chosen root, Logs or CustomData folder, application
// bundle, realmlist, or executable to the supported clients it contains.
func Resolve(path string, _ tenant.Layout) ([]Install, error) {
	path = filepath.Clean(path)
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}

	dir, climb := path, 0
	if !fi.IsDir() {
		dir, climb = filepath.Dir(path), 6
	} else {
		base := strings.ToLower(filepath.Base(path))
		if strings.Contains(strings.ToLower(path), ".app") || base == "logs" || base == "customdata" || base == "data" {
			climb = 6
		}
	}

	for {
		if found := scan(dir); len(found) > 0 {
			return found, nil
		}
		if host, err := ReadRealmlist(dir); err == nil {
			if _, ok := tenant.ForRealm(host); !ok {
				return nil, &UnsupportedRealmError{Host: host}
			}
		}
		parent := filepath.Dir(dir)
		if climb == 0 || parent == dir {
			return nil, ErrNotFound
		}
		dir, climb = parent, climb-1
	}
}

func scan(root string) []Install {
	var out []Install
	if inst, ok := installAt(root); ok {
		out = append(out, inst)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if inst, ok := installAt(filepath.Join(root, e.Name())); ok {
			out = append(out, inst)
		}
	}
	return out
}

func installAt(dir string) (Install, bool) {
	if product, ok := flavorProduct(dir); ok {
		install := foreverInstall(dir)
		// Retail, modern classic, beta and PTR clients (and other Blizzard
		// games) name their own product: they are not Forever. The 1.14.2
		// client behind HermesProxy is the one other product Sidekick serves.
		if product != "" && product != foreverProduct && install.DetectedLogFormat != logformat.LogFormatHermesproxy1142Cc {
			return Install{}, false
		}
		return install, true
	}
	host, err := ReadRealmlist(dir)
	if err != nil {
		return Install{}, false
	}
	realm, ok := tenant.ForRealm(host)
	if !ok {
		return Install{}, false
	}
	return legacyInstall(dir, host, realm), true
}

// ReadRealmlist finds and parses a legacy client's realmlist.wtf. Clients place
// it either beside Wow.exe or under a localized Data/<locale> directory.
func ReadRealmlist(dir string) (string, error) {
	paths := []string{filepath.Join(dir, "realmlist.wtf")}
	localized, _ := filepath.Glob(filepath.Join(dir, "Data", "*", "realmlist.wtf"))
	paths = append(paths, localized...)
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		host := parseRealmlist(f)
		_ = f.Close()
		if host != "" {
			return host, nil
		}
	}
	return "", ErrNotFound
}

func parseRealmlist(r io.Reader) string {
	s := bufio.NewScanner(r)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if i := strings.IndexAny(line, "#;"); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) < 3 || !strings.EqualFold(fields[0], "set") || !strings.EqualFold(fields[1], "realmlist") {
			continue
		}
		host := strings.Trim(fields[2], "\"'")
		host = strings.TrimSuffix(strings.ToLower(host), ".")
		if colon := strings.LastIndex(host, ":"); colon > 0 {
			host = host[:colon]
		}
		return host
	}
	return ""
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
