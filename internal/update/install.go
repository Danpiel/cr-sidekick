package update

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"

	selfupdate "github.com/creativeprojects/go-selfupdate"

	"github.com/Danpiel/cr-sidekick/internal/legacy"
)

// repository is Danpiel/cr-sidekick (Danpiel/chronicle-sidekick before 0.25.0; GitHub redirects the old name, which
// older versions still ask for). Its releases are signed with its own key (update-signing-cert.pem), so a release
// of the upstream it began from, Emyrk/chronicle-sidekick, never replaces it.
const repository = "Danpiel/cr-sidekick"

//go:embed update-signing-cert.pem
var updateSigningCertificate []byte

// Installer downloads, authenticates, and installs release artifacts for the
// current operating system and architecture.
type Installer struct {
	updater *selfupdate.Updater
}

// NewInstaller creates an installer that requires both a SHA-256 entry in
// checksums.txt and a valid project-owned ECDSA signature on checksums.txt.
func NewInstaller() (*Installer, error) {
	executable, err := selfupdate.ExecutablePath()
	if err != nil {
		return nil, fmt.Errorf("locate Sidekick executable: %w", err)
	}
	updater, err := newUpdater(portableAssetFilter(runtime.GOOS, runtime.GOARCH, executable))
	if err != nil {
		return nil, err
	}
	return &Installer{updater: updater}, nil
}

func newUpdater(filter string) (*selfupdate.Updater, error) {
	source, err := selfupdate.NewGitHubSource(selfupdate.GitHubConfig{})
	if err != nil {
		return nil, fmt.Errorf("create GitHub update source: %w", err)
	}
	updater, err := selfupdate.NewUpdater(selfupdate.Config{
		Source:        source,
		Validator:     newValidator(updateSigningCertificate),
		Filters:       []string{filter},
		UniversalArch: "all",
	})
	if err != nil {
		return nil, fmt.Errorf("create updater: %w", err)
	}
	return updater, nil
}

// portableAssetFilter uniquely selects the executable/archive intended for
// in-place updates. Release pages also contain first-install artifacts such as
// Windows setup executables and macOS disk images, which must never replace the
// running executable directly.
//
// A release has every portable asset twice: as CR-Sidekick-*, and as Chronicle-Sidekick-* for the updater of versions
// before 0.39.0. An archive holds the program under its own name and the updater looks for the name of the running
// one, so a Linux copy still called chronicle-sidekick takes the old archive.
func portableAssetFilter(goos, goarch, executable string) string {
	extension := `\.tar\.gz`
	if goos == "windows" {
		extension = `\.exe`
	}
	product := legacy.Executable
	if goos != "windows" && filepath.Base(executable) == legacy.OldExecutable {
		product = legacy.OldExecutable
	}
	name := product + "-" + goos + "-" + goarch
	return `(?i)(?:^|/)` + regexp.QuoteMeta(name) + extension + `$`
}

func setupAssetFilter(goarch string) string {
	return `(?i)(?:^|/)` + regexp.QuoteMeta("CR-Sidekick-Setup-windows-"+goarch) + `\.exe$`
}

// DownloadSetup downloads the Windows setup of version, authenticated like an update, into the new folder dir and
// returns its path.
func DownloadSetup(ctx context.Context, version, dir string) (string, error) {
	updater, err := newUpdater(setupAssetFilter(runtime.GOARCH))
	if err != nil {
		return "", err
	}
	release, found, err := updater.DetectVersion(ctx, selfupdate.ParseSlug(repository), "v"+version)
	if err != nil {
		return "", fmt.Errorf("find the setup of %s: %w", version, err)
	}
	if !found {
		return "", fmt.Errorf("release %s has no setup for this computer", version)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// The updater replaces a file; give it one.
	path := filepath.Join(dir, "CR-Sidekick-Setup.exe")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		return "", err
	}
	if err := updater.UpdateTo(ctx, release, path); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("download the setup of %s: %w", version, err)
	}
	return path, nil
}

func newValidator(certificate []byte) selfupdate.Validator {
	return selfupdate.NewChecksumWithECDSAValidator("checksums.txt", certificate)
}

func shouldInstall(current, latest string, force bool) bool {
	return force || Newer(current, latest)
}

// InstallLatest replaces the running executable with the newest authenticated
// release. macOS app bundles are updated by Sparkle instead.
func (i *Installer) InstallLatest(ctx context.Context, current string, force bool) (string, error) {
	if runtime.GOOS == "darwin" {
		return "", errors.New("macOS updates are managed by Sparkle")
	}
	if current == "" || current == "dev" {
		return "", errors.New("development builds cannot update themselves")
	}
	release, found, err := i.updater.DetectLatest(ctx, selfupdate.ParseSlug(repository))
	if err != nil {
		return "", fmt.Errorf("find signed update: %w", err)
	}
	if !found {
		return "", errors.New("no signed update is available for this platform")
	}
	if !shouldInstall(current, release.Version(), force) {
		return "", fmt.Errorf("version %s is already current", current)
	}
	executable, err := selfupdate.ExecutablePath()
	if err != nil {
		return "", fmt.Errorf("locate Sidekick executable: %w", err)
	}
	if err := i.updater.UpdateTo(ctx, release, executable); err != nil {
		return "", fmt.Errorf("install version %s: %w", release.Version(), err)
	}
	return release.Version(), nil
}
