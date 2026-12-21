//go:build windows

package wowdir

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// platformRoots lists what Windows knows about WoW installs. Every source is
// best effort: a missing key, file or permission just adds nothing.
func platformRoots() []string {
	var roots []string
	roots = append(roots, blizzardRegistryRoots()...)
	roots = append(roots, uninstallRoots()...)
	roots = append(roots, productDBRoots()...)
	roots = localRoots(roots)
	roots = append(roots, runningClientRoots()...)
	roots = append(roots, fixedDriveRoots()...)
	return roots
}

// localRoots leaves out the folders on network shares, disc drives and drives that are gone: an entry left by an old
// install there would hold every look for WoW until Windows gives up on the drive. A client on a share is still found
// while it runs, and can be added by hand.
func localRoots(roots []string) []string {
	var out []string
	for _, root := range roots {
		volume := filepath.VolumeName(filepath.Clean(root))
		if len(volume) != 2 || volume[1] != ':' { // a \\server\share path
			continue
		}
		p, err := windows.UTF16PtrFromString(volume + `\`)
		if err != nil {
			continue
		}
		switch windows.GetDriveType(p) {
		case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_RAMDISK:
			out = append(out, root)
		}
	}
	return out
}

// blizzardRegistryRoots reads World of Warcraft's InstallPath (and the older
// GamePath, an executable) from Blizzard's keys, with their parents.
func blizzardRegistryRoots() []string {
	var roots []string
	for _, k := range []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Blizzard Entertainment\World of Warcraft`},
		{registry.LOCAL_MACHINE, `SOFTWARE\Blizzard Entertainment\World of Warcraft`},
		{registry.CURRENT_USER, `SOFTWARE\Blizzard Entertainment\World of Warcraft`},
	} {
		key, err := registry.OpenKey(k.root, k.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		if v, _, err := key.GetStringValue("InstallPath"); err == nil {
			roots = append(roots, withParent(v)...)
		}
		if v, _, err := key.GetStringValue("GamePath"); err == nil && strings.TrimSpace(v) != "" {
			roots = append(roots, withParent(filepath.Dir(strings.TrimSpace(v)))...)
		}
		_ = key.Close()
	}
	return roots
}

// uninstallRoots reads InstallLocation of the uninstall entries named World
// of Warcraft (Battle.net writes one per game).
func uninstallRoots() []string {
	var roots []string
	for _, k := range []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`},
		{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
		{registry.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
	} {
		key, err := registry.OpenKey(k.root, k.path, registry.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		names, _ := key.ReadSubKeyNames(-1)
		_ = key.Close()
		for _, name := range names {
			sub, err := registry.OpenKey(k.root, k.path+`\`+name, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			display, _, _ := sub.GetStringValue("DisplayName")
			location, _, _ := sub.GetStringValue("InstallLocation")
			_ = sub.Close()
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(display)), "world of warcraft") && strings.TrimSpace(location) != "" {
				roots = append(roots, withParent(location)...)
			}
		}
	}
	return roots
}

// productDBRoots reads the WoW install paths from Battle.net's product.db.
func productDBRoots() []string {
	programData := os.Getenv("ProgramData")
	if programData == "" {
		programData = `C:\ProgramData`
	}
	f, err := os.Open(filepath.Join(programData, "Battle.net", "Agent", "product.db"))
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil {
		return nil
	}
	var roots []string
	for _, p := range productDBInstallPaths(data) {
		roots = append(roots, withParent(filepath.FromSlash(p))...)
	}
	return roots
}

// runningClientRoots lists the folders of running Wow*.exe processes (and
// their parents), from one process snapshot.
func runningClientRoots() []string {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer func() { _ = windows.CloseHandle(snap) }()
	var roots []string
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if !isClientExe(windows.UTF16ToString(e.ExeFile[:])) {
			continue
		}
		if exe := processImage(e.ProcessID); exe != "" {
			roots = append(roots, withParent(filepath.Dir(exe))...)
		}
	}
	return roots
}

// processImage is a process's executable path, with the least access right.
func processImage(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var buf [windows.MAX_LONG_PATH]uint16
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

// fixedDriveRoots probes the usual WoW folders on every fixed drive.
func fixedDriveRoots() []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var roots []string
	for i := 0; i < 26; i++ {
		if mask&(1<<i) == 0 {
			continue
		}
		drive := string(rune('A'+i)) + `:\`
		root, err := windows.UTF16PtrFromString(drive)
		if err != nil || windows.GetDriveType(root) != windows.DRIVE_FIXED {
			continue
		}
		for _, p := range driveCandidates(drive) {
			if exists(p) {
				roots = append(roots, p)
			}
		}
	}
	return roots
}
