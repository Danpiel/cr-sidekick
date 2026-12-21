//go:build !windows

package main

import (
	"os"
	"strings"
)

// systemLanguage is the language of the session, as a two-letter code ("ru").
func systemLanguage() string {
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(name); v != "" {
			code, _, _ := strings.Cut(v, "_")
			return code
		}
	}
	return ""
}
