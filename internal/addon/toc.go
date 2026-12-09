package addon

import (
	"bufio"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// TOC is what the game takes from an addon's .toc: it reads the file once, at start, and keeps it until it quits.
type TOC struct {
	// Version is "## Version", "" when there is none.
	Version string
	// Files are the files the game loads, in order, in the form fileKey gives.
	Files []string
	// Load are the directives that change what and how the game loads (SavedVariables, dependencies, load on
	// demand), keys and values in lower case without spaces.
	Load map[string]string
}

// ParseTOC reads a .toc. A byte order mark and CRLF line ends are fine.
func ParseTOC(r io.Reader) TOC {
	t := TOC{Load: map[string]string{}}
	scanner := bufio.NewScanner(io.LimitReader(r, 1<<20))
	for first := true; scanner.Scan(); first = false {
		line := scanner.Text()
		if first {
			line = strings.TrimPrefix(line, string(rune(0xFEFF))) // a byte order mark
		}
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case strings.HasPrefix(line, "##"):
			key, value, ok := strings.Cut(strings.TrimPrefix(line, "##"), ":")
			if !ok {
				continue
			}
			key = strings.ToLower(strings.TrimSpace(key))
			if key == "version" {
				t.Version = strings.TrimSpace(value)
			}
			if loadDirective(key) {
				t.Load[key] = strings.ToLower(strings.Join(strings.Fields(value), ""))
			}
		case strings.HasPrefix(line, "#"): // a comment
		default:
			t.Files = append(t.Files, fileKey(line))
		}
	}
	return t
}

// readTOC reads the .toc at path.
func readTOC(path string) (TOC, error) {
	f, err := os.Open(path)
	if err != nil {
		return TOC{}, err
	}
	defer func() { _ = f.Close() }()
	return ParseTOC(f), nil
}

// SameLoad reports whether the game loads t and o alike: the same files in the same order, with the same load
// directives. The title, notes, version and other metadata may differ.
func (t TOC) SameLoad(o TOC) bool {
	return slices.Equal(t.Files, o.Files) && maps.Equal(t.Load, o.Load)
}

// loadDirective reports whether a .toc directive (its key in lower case) changes what the game loads, or how.
func loadDirective(key string) bool {
	switch key {
	case "savedvariables", "savedvariablespercharacter", "requireddeps", "optionaldeps", "loadondemand", "loadwith",
		"loadmanagers", "defaultstate":
		return true
	}
	return strings.HasPrefix(key, "dep") // Dependencies, or any Dep...
}

// fileKey is a path inside an addon folder as the game matches it: slashes, in lower case.
func fileKey(p string) string {
	return strings.ToLower(filepath.ToSlash(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")))
}
