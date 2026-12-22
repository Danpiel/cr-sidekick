// Package addon installs and updates the guild addon, Chain Reaction Companion, in a WoW Forever folder from its
// GitHub releases. A development copy (a link or a git checkout) is never touched, and the replaced version is kept
// as a backup outside Interface/AddOns, so the game does not load it.
//
// The addon was ChronicleCompanionForever until it was renamed ChainReactionCompanion. Sidekick takes release zips
// under either name and installs a zip under its own folder name, as the game wants the folder and its .toc to share
// a name. An install moves the folder under the other name to the backups too, so the game never loads both, and
// MigrateSavedVariables copies the old SavedVariables file to the new name. The data in the
// file moves to its present name, ChainReactionCompanionDB, by the addon itself.
package addon

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/legacy"
)

const (
	// Repo is the GitHub repository whose releases carry the addon as a zip.
	Repo = "Danpiel/ChainReactionCompanion"
	// OldRepo is Repo's name before the rename. GitHub redirects it to Repo; LatestFrom asks it when Repo is not
	// found, as before the rename.
	OldRepo = "Danpiel/ChronicleCompanionForever"
	// Folder is the addon's folder in Interface/AddOns, the zip's top folder, and the name of its .toc and of its
	// SavedVariables file.
	Folder = "ChainReactionCompanion"
	// OldFolder is Folder's name before the rename.
	OldFolder = "ChronicleCompanionForever"
	// DefaultAPIBase is GitHub's API.
	DefaultAPIBase = "https://api.github.com"
	// BackupFolder, in Interface/, holds the replaced versions.
	BackupFolder = legacy.BackupDir
	// KeepBackups is how many replaced versions are kept.
	KeepBackups = 3
	// MaxZipSize caps the download.
	MaxZipSize = 20 << 20
	// maxUnpacked caps the zip's unpacked size.
	maxUnpacked = 200 << 20
)

// Folders are the addon's folder names, the current one first.
var Folders = [...]string{Folder, OldFolder}

var (
	// ErrDevFolder means the installed addon is a link or a git checkout,
	// which Sidekick leaves alone.
	ErrDevFolder = errors.New("addon: the installed addon is a development copy")
	// ErrNoZip means the latest release has no zip asset.
	ErrNoZip = errors.New("addon: the latest release has no zip")
	// ErrBadZip means the zip is not one addon folder (ChainReactionCompanion or ChronicleCompanionForever) with its
	// .toc, or holds paths that leave it.
	ErrBadZip = errors.New("addon: not a Chain Reaction Companion release zip")
	// ErrTooLarge means the download is larger than MaxZipSize.
	ErrTooLarge = errors.New("addon: the download is too large")
)

const userAgent = "CRSidekick"

// Release is a published addon version.
type Release struct {
	// Version is the release tag without a leading "v", as the .toc has it.
	Version string
	// ZipURL is the release's zip asset.
	ZipURL string
	// PageURL is the release's page on GitHub.
	PageURL string
}

// Latest returns the latest release of Repo.
func Latest(ctx context.Context, c *http.Client) (Release, error) {
	return LatestFrom(ctx, c, DefaultAPIBase)
}

// statusError is GitHub's answer when it is not 200.
type statusError int

func (e statusError) Error() string {
	return fmt.Sprintf("addon: GitHub answered %d for the latest release", int(e))
}

// LatestFrom is Latest against another API base URL (a mirror, or a test server).
func LatestFrom(ctx context.Context, c *http.Client, apiBase string) (Release, error) {
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	rel, err := latestOf(ctx, c, apiBase, Repo)
	if code := statusError(0); errors.As(err, &code) && code == http.StatusNotFound {
		rel, err = latestOf(ctx, c, apiBase, OldRepo)
	}
	return rel, err
}

func latestOf(ctx context.Context, c *http.Client, apiBase, repo string) (Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(apiBase, "/")+"/repos/"+repo+"/releases/latest", nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.Do(req)
	if err != nil {
		return Release{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Release{}, statusError(resp.StatusCode)
	}
	var out struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return Release{}, fmt.Errorf("addon: read the latest release: %w", err)
	}
	rel := Release{Version: strings.TrimPrefix(strings.TrimPrefix(out.TagName, "v"), "V"), PageURL: out.HTMLURL}
	// Prefer the addon's own zip when a release carries several: under the current name, then the old one.
	best := len(Folders) + 1
	for _, a := range out.Assets {
		if !strings.HasSuffix(strings.ToLower(a.Name), ".zip") || a.URL == "" {
			continue
		}
		rank := len(Folders)
		for i, name := range Folders {
			if strings.HasPrefix(a.Name, name) {
				rank = i
				break
			}
		}
		if rank < best {
			rel.ZipURL, best = a.URL, rank
		}
	}
	if rel.ZipURL == "" {
		return rel, ErrNoZip
	}
	return rel, nil
}

// Installed is the addon as found in a WoW folder.
type Installed struct {
	// Version is the .toc's "## Version", "" when it has none.
	Version string
	// Dir is the addon folder.
	Dir string
	// Folder is the folder's name, Folder or OldFolder.
	Folder string
	// Dev is set for a link (symlink or junction) or a git checkout: Install never touches it. Find also sets it
	// when the addon's folder under its other name is one, as an install would move that folder too.
	Dev bool
}

// FolderDir is the addon folder called name in a WoW Forever install.
func FolderDir(installDir, name string) string {
	return filepath.Join(installDir, "Interface", "AddOns", name)
}

// Dir is the addon folder of a WoW Forever install, under the current name.
func Dir(installDir string) string { return FolderDir(installDir, Folder) }

// Find reports the addon in installDir (the folder with Interface/ and WTF/): under the current name, else under the
// old one.
func Find(installDir string) (Installed, bool) {
	all := findAll(installDir)
	if len(all) == 0 {
		return Installed{}, false
	}
	out := all[0]
	for _, in := range all[1:] {
		out.Dev = out.Dev || in.Dev
	}
	return out, true
}

// InstalledFolder is the name of the addon folder installDir has, the current name first; "" when it has neither.
// A link counts, as the game loads it.
func InstalledFolder(installDir string) string {
	for _, name := range Folders {
		if info, err := os.Stat(FolderDir(installDir, name)); err == nil && info.IsDir() {
			return name
		}
	}
	return ""
}

// SavedVariablesFiles are the names the addon's SavedVariables file may have in an account's SavedVariables folder,
// in the order to look for them. The game names the file after the addon's folder, so the installed folder's name
// comes first; the other name is the fallback for an account the installed addon has not saved in yet.
func SavedVariablesFiles(installDir string) []string {
	if InstalledFolder(installDir) == OldFolder {
		return []string{OldFolder + ".lua", Folder + ".lua"}
	}
	return []string{Folder + ".lua", OldFolder + ".lua"}
}

// findAll reports the addon under each name installDir has it, the current name first.
func findAll(installDir string) []Installed {
	var out []Installed
	for _, name := range Folders {
		if in, ok := findFolder(installDir, name); ok {
			out = append(out, in)
		}
	}
	return out
}

func findFolder(installDir, name string) (Installed, bool) {
	dir := FolderDir(installDir, name)
	info, err := os.Lstat(dir)
	if err != nil {
		return Installed{}, false
	}
	out := Installed{Dir: dir, Folder: name}
	switch {
	case info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0:
		out.Dev = true // a symlink, or a junction or other reparse point on Windows
	case !info.IsDir():
		return Installed{}, false
	}
	if _, err := os.Readlink(dir); err == nil {
		out.Dev = true
	}
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		out.Dev = true
	}
	if toc, err := readTOC(filepath.Join(dir, name+".toc")); err == nil {
		out.Version = toc.Version
	}
	return out, true
}

// checkNotDev refuses an install over a development copy under either name.
func checkNotDev(installDir string) error {
	for _, in := range findAll(installDir) {
		if in.Dev {
			return fmt.Errorf("%w: %s is a link or a git checkout; update it yourself", ErrDevFolder, in.Dir)
		}
	}
	return nil
}

// Package is a downloaded release whose zip passed the checks, ready to install in any number of WoW folders.
type Package struct {
	Release Release
	// Folder is the zip's top folder, Folder or OldFolder: the folder it installs as.
	Folder string
	// TOC is the release's .toc.
	TOC TOC

	zr *zip.Reader
}

// Download fetches rel's zip and checks it.
func Download(ctx context.Context, c *http.Client, rel Release) (*Package, error) {
	if rel.ZipURL == "" {
		return nil, ErrNoZip
	}
	if c == nil {
		c = &http.Client{Timeout: 5 * time.Minute}
	}
	data, err := download(ctx, c, rel.ZipURL)
	if err != nil {
		return nil, err
	}
	return newPackage(rel, data)
}

func newPackage(rel Release, data []byte) (*Package, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadZip, err)
	}
	folder, err := checkZip(zr)
	if err != nil {
		return nil, err
	}
	p := &Package{Release: rel, Folder: folder, zr: zr}
	for _, f := range zr.File {
		if name, _ := zipName(f.Name); name == folder+"/"+folder+".toc" {
			rc, err := f.Open()
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrBadZip, err)
			}
			p.TOC = ParseTOC(rc)
			_ = rc.Close()
		}
	}
	return p, nil
}

// files are the package's files (no folders), relative to its folder, in the form fileKey gives.
func (p *Package) files() []string {
	var out []string
	for _, f := range p.zr.File {
		name, _ := zipName(f.Name)
		if _, rest, ok := strings.Cut(name, "/"); ok && rest != "" && !f.Mode().IsDir() {
			out = append(out, fileKey(rest))
		}
	}
	return out
}

// Reloadable reports whether the running game, which loaded the addon as installDir has it now, loads p whole at its
// next /reload. The game reads the addon list and each .toc once, at start, and only knows the files that were there
// then; a /reload reads those files again. So p must keep the folder's name (and leave no folder under the other name
// to move away), load the same files as the installed .toc with the same directives, and bring no file the installed
// folder lacks.
func (p *Package) Reloadable(installDir string) bool {
	all := findAll(installDir)
	if len(all) != 1 || all[0].Folder != p.Folder {
		return false
	}
	installed, err := readTOC(filepath.Join(all[0].Dir, p.Folder+".toc"))
	if err != nil || !installed.SameLoad(p.TOC) {
		return false
	}
	have, err := folderFiles(all[0].Dir)
	if err != nil {
		return false
	}
	for _, f := range p.files() {
		if !have[f] {
			return false
		}
	}
	return true
}

// folderFiles lists the files under dir, in the form fileKey gives.
func folderFiles(dir string) (map[string]bool, error) {
	out := map[string]bool{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out[fileKey(rel)] = true
		return nil
	})
	return out, err
}

// Plan is what an automatic update does in one WoW folder.
type Plan int

const (
	// Skip: no addon there, a development copy, or not older than the release.
	Skip Plan = iota
	// InstallNow: the game is closed, or its next /reload loads the release whole.
	InstallNow
	// InstallAtExit: the game runs and needs a restart to load the release, so it waits for the game to close.
	InstallAtExit
)

// PlanFor decides the automatic update of installDir to p. Only an installed addon that is not a development copy
// and is older than p is updated: with the game closed right away, with the game running right away only when the
// next /reload loads p whole (Reloadable), and otherwise once the game has closed.
func (p *Package) PlanFor(installDir string, gameRunning bool) Plan {
	in, ok := Find(installDir)
	if !ok || in.Dev || !Newer(p.Release.Version, in.Version) {
		return Skip
	}
	if !gameRunning || p.Reloadable(installDir) {
		return InstallNow
	}
	return InstallAtExit
}

// Install downloads rel and installs it in installDir (Package.Install). A development copy is refused before the
// download.
func Install(ctx context.Context, c *http.Client, installDir string, rel Release) error {
	if rel.ZipURL == "" {
		return ErrNoZip
	}
	if err := checkNotDev(installDir); err != nil {
		return err
	}
	p, err := Download(ctx, c, rel)
	if err != nil {
		return err
	}
	return p.Install(installDir)
}

// Install puts p in installDir's Interface/AddOns, as Interface/AddOns/<p.Folder>. The zip is unpacked into a
// temporary folder inside Interface/; the installed addon, under either name, is moved to
// Interface/CRSidekick-Backup/<folder>-<version>-<unix>, and the new folder is renamed into place. At most
// KeepBackups backups are kept. A development copy under either name is refused with ErrDevFolder.
func (p *Package) Install(installDir string) error {
	if err := checkNotDev(installDir); err != nil {
		return err
	}
	iface := filepath.Join(installDir, "Interface")
	target := FolderDir(installDir, p.Folder)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(iface, ".CRSidekick-install-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err := extract(p.zr, tmp); err != nil {
		return err
	}
	fresh := filepath.Join(tmp, p.Folder)

	old := findAll(installDir)
	if len(old) == 0 {
		return os.Rename(fresh, target)
	}
	backups := filepath.Join(iface, BackupFolder)
	if err := os.MkdirAll(backups, 0o755); err != nil {
		return err
	}
	type move struct{ from, to string }
	var moved []move
	// restore puts the moved folders back and names those it could not.
	restore := func() string {
		var stuck []string
		for i := len(moved) - 1; i >= 0; i-- {
			if err := os.Rename(moved[i].to, moved[i].from); err != nil {
				stuck = append(stuck, moved[i].to)
			}
		}
		return strings.Join(stuck, ", ")
	}
	for _, in := range old {
		backup := backupPath(backups, in.Folder, in.Version, time.Now().Unix())
		if err := os.Rename(in.Dir, backup); err != nil {
			err = fmt.Errorf("addon: move the installed version aside (is the game running?): %w", err)
			if stuck := restore(); stuck != "" {
				err = fmt.Errorf("%w; the previous version is in %s", err, stuck)
			}
			return err
		}
		moved = append(moved, move{in.Dir, backup})
	}
	if err := os.Rename(fresh, target); err != nil {
		err = fmt.Errorf("addon: put the new version in place: %w", err)
		if stuck := restore(); stuck != "" {
			err = fmt.Errorf("%w; the previous version is in %s", err, stuck)
		}
		return err
	}
	pruneBackups(backups)
	return nil
}

func download(ctx context.Context, c *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("addon: the download answered %d", resp.StatusCode)
	}
	if resp.ContentLength > MaxZipSize {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, resp.ContentLength)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxZipSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxZipSize {
		return nil, fmt.Errorf("%w: more than %d bytes", ErrTooLarge, MaxZipSize)
	}
	return data, nil
}

// zipName returns an entry's cleaned slash path, or an error for one that is
// absolute, has a drive or stream colon, or climbs out.
func zipName(name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, ":") {
		return "", fmt.Errorf("%w: entry %q", ErrBadZip, name)
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return "", fmt.Errorf("%w: entry %q leaves the folder", ErrBadZip, name)
		}
	}
	return path.Clean(name), nil
}

// checkZip requires one top folder, Folder or OldFolder, with its .toc in it, only files and folders, and a sane
// unpacked size. It returns the top folder.
func checkZip(zr *zip.Reader) (string, error) {
	top := ""
	toc := false
	var total uint64
	for _, f := range zr.File {
		name, err := zipName(f.Name)
		if err != nil {
			return "", err
		}
		first, _, _ := strings.Cut(name, "/")
		if top == "" {
			for _, known := range Folders {
				if first == known {
					top = known
				}
			}
			if top == "" {
				return "", fmt.Errorf("%w: %q is outside the one top folder %s", ErrBadZip, f.Name, Folder)
			}
		}
		if first != top {
			return "", fmt.Errorf("%w: %q is outside the one top folder %s", ErrBadZip, f.Name, top)
		}
		if mode := f.Mode(); !mode.IsDir() && !mode.IsRegular() {
			return "", fmt.Errorf("%w: %q is not a plain file", ErrBadZip, f.Name)
		}
		if name == top+"/"+top+".toc" && !f.Mode().IsDir() {
			toc = true
		}
		total += f.UncompressedSize64
		if total > maxUnpacked {
			return "", fmt.Errorf("%w: unpacks to more than %d bytes", ErrBadZip, maxUnpacked)
		}
	}
	if top == "" {
		return "", fmt.Errorf("%w: empty", ErrBadZip)
	}
	if !toc {
		return "", fmt.Errorf("%w: no %s/%s.toc", ErrBadZip, top, top)
	}
	return top, nil
}

// extract unpacks a checked zip into dest.
func extract(zr *zip.Reader, dest string) error {
	for _, f := range zr.File {
		name, err := zipName(f.Name)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, filepath.FromSlash(name))
		if rel, err := filepath.Rel(dest, target); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("%w: entry %q leaves the folder", ErrBadZip, f.Name)
		}
		if f.Mode().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := extractFile(f, target); err != nil {
			return err
		}
	}
	return nil
}

func extractFile(f *zip.File, target string) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBadZip, err)
	}
	defer func() { _ = rc.Close() }()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(rc, int64(f.UncompressedSize64)+1))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if uint64(n) > f.UncompressedSize64 {
		return fmt.Errorf("%w: %q is larger than its header says", ErrBadZip, f.Name)
	}
	return nil
}

// backup is one replaced version in the backup folder.
type backup struct {
	name string
	unix int64
}

// listBackups returns the backups under either folder name, newest first.
func listBackups(dir string) []backup {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var list []backup
	for _, e := range entries {
		name := e.Name()
		known := false
		for _, folder := range Folders {
			known = known || strings.HasPrefix(name, folder+"-")
		}
		if !known {
			continue
		}
		unix, err := strconv.ParseInt(name[strings.LastIndex(name, "-")+1:], 10, 64)
		if err != nil {
			continue
		}
		list = append(list, backup{name, unix})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].unix != list[j].unix {
			return list[i].unix > list[j].unix
		}
		return list[i].name > list[j].name
	})
	return list
}

// backupPath names a backup <folder>-<version>-<unix>. The time is past every existing backup's, so the names keep
// the order the backups were made in, even within one second.
func backupPath(dir, folder, version string, unix int64) string {
	safe := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '+' {
			return r
		}
		return '_'
	}, version)
	if safe == "" {
		safe = "unknown"
	}
	if list := listBackups(dir); len(list) > 0 && list[0].unix >= unix {
		unix = list[0].unix + 1
	}
	for ; ; unix++ {
		p := filepath.Join(dir, fmt.Sprintf("%s-%s-%d", folder, safe, unix))
		if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
			return p
		}
	}
}

// pruneBackups keeps the KeepBackups newest backups.
func pruneBackups(dir string) {
	list := listBackups(dir)
	for _, b := range list[min(len(list), KeepBackups):] {
		_ = os.RemoveAll(filepath.Join(dir, b.name))
	}
}
