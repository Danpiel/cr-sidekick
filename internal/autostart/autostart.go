// Package autostart registers the uploader to start at login.
package autostart

import (
	"fmt"
	"strings"
)

const (
	// Name identifies Sidekick in Windows' login-item list, unixName in the others.
	Name     = "CR Sidekick"
	unixName = "cr-sidekick"
	// oldName and oldUnixName are the names until 0.39.0. An entry under them counts as Sidekick's; Set replaces it.
	oldName     = "com.chronicle.uploader"
	oldUnixName = "chronicle-sidekick"
)

const backgroundArg = "--background"

func plist(exe string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>%s</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
</dict>
</plist>
`, unixName, xmlEscape(exe), backgroundArg)
}

func desktopEntry(exe string) string {
	// Exec values are space-separated; quote the path.
	quoted := `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`).Replace(exe) + `"`
	return fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=CR Sidekick
Comment=WoW combat logs, raid loot and the guild addon
Exec=%s %s
X-GNOME-Autostart-enabled=true
`, quoted, backgroundArg)
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}
