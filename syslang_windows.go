//go:build windows

package main

import (
	"strings"

	"golang.org/x/sys/windows"
)

// systemLanguage is the language Windows itself speaks, as a two-letter code ("ru").
func systemLanguage() string {
	langs, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil || len(langs) == 0 {
		return ""
	}
	code, _, _ := strings.Cut(langs[0], "-")
	return code
}
