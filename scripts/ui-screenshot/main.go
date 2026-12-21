//go:build windows || (linux && cgo)

// Command ui-screenshot draws Sidekick's settings window off screen with demo data and saves each page, in English
// and Russian, as PNG files: go run ./scripts/ui-screenshot -out shots
//
// With -window it opens the real window with the same demo data instead, for a look at the live interface:
// go run ./scripts/ui-screenshot -window -lang ru
package main

import (
	"flag"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/i18n"
	"github.com/Danpiel/cr-sidekick/internal/ui"
)

func main() {
	out := flag.String("out", "shots", "folder for the PNG files")
	scale := flag.Float64("scale", 1.5, "pixels per dp")
	width := flag.Int("width", 1040, "window width in dp")
	minHeight := flag.Int("height", 740, "smallest window height in dp; a longer page makes a taller picture")
	window := flag.Bool("window", false, "open the real window with the demo data instead of saving PNG files")
	lang := flag.String("lang", i18n.English, "the window's language, with -window")
	fresh := flag.Bool("fresh", false, "show a fresh install, with -window")
	page := flag.String("page", "logs", "the page the window opens on, with -window: logs, guild or app")
	flag.Parse()
	if *window {
		showWindow(*lang, *fresh, map[string]ui.Page{"guild": ui.PageGuild, "app": ui.PageApp}[*page])
		return
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		log.Fatal(err)
	}
	now := time.Date(2026, 12, 5, 21, 14, 0, 0, time.Local)
	pages := []struct {
		name  string
		page  ui.Page
		state func(string, time.Time) ui.State
	}{{"logs", ui.PageLogs, demo}, {"guild", ui.PageGuild, demo}, {"app", ui.PageApp, demo}, {"first", ui.PageLogs, demoFresh}}
	for _, lang := range []string{i18n.English, i18n.Russian} {
		for _, p := range pages {
			s := p.state(lang, now)
			var open []string
			if p.page == ui.PageApp {
				open = []string{"folder:format:" + s.Folders[1].Path}
			}
			img, err := render(s, p.page, *width, *minHeight, float32(*scale), now, open)
			if err != nil {
				log.Fatal(err)
			}
			path := filepath.Join(*out, fmt.Sprintf("sidekick-%s-%s.png", p.name, lang))
			if err := save(path, img); err != nil {
				log.Fatal(err)
			}
			fmt.Println(path)
		}
	}
}

// render draws a page tall enough for all of it, then crops the picture below the last card.
func render(s ui.State, page ui.Page, wDp, minDp int, scale float32, now time.Time, open []string) (image.Image, error) {
	w := int(float32(wDp) * scale)
	tall := int(3000 * scale)
	img, err := ui.Render(s, page, w, tall, scale, now, open...)
	if err != nil {
		return nil, err
	}
	bg := img.RGBAAt(w-2, tall-2)
	sidebar := int(232 * scale)
	bottom := 0
	for y := tall - 1; y >= 0 && bottom == 0; y-- {
		for x := sidebar + 2; x < w-int(12*scale); x++ {
			if img.RGBAAt(x, y) != bg {
				bottom = y
				break
			}
		}
	}
	h := bottom + int(30*scale)
	if min := int(float32(minDp) * scale); h < min {
		h = min
	}
	if h >= tall {
		return img, nil
	}
	// Draw again at the final height, so the sidebar's footer sits at the bottom as it does in the window.
	return ui.Render(s, page, w, h, scale, now, open...)
}

func save(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func demo(lang string, now time.Time) ui.State {
	formats := []ui.Option{
		{Value: "v22-cleu", Label: "WoW Forever"},
		{Value: "1.12a-cc-addon", Label: "Vanilla 1.12a"},
		{Value: "hermesproxy_1_14_2_cc", Label: "Classic 1.14.2 through HermesProxy"},
		{Value: "2.4.3-cc-addon", Label: "TBC 2.4.3"},
		{Value: "3.3.5a-cc-addon", Label: "Wrath 3.3.5a"},
	}
	const mb = 1 << 20
	return ui.State{
		Lang:         lang,
		Version:      "0.38.0",
		StartAtLogin: true,
		SelfUpdate:   true,
		AutoUpdate:   true,
		Chronicle: ui.Chronicle{
			Target:    ui.TargetForeverLogs,
			Targets:   []ui.Option{{Value: ui.TargetForeverLogs, Label: "Forever Logs"}, {Value: ui.TargetChronicle, Label: "Chronicle"}},
			Connected: true, Site: "foreverlogs.gg", User: "Danpiel", Guild: "5",
			Guilds: []ui.Option{{Value: "0", Label: i18n.T(lang, "flogs.personal")}, {Value: "5", Label: "Chain Reaction"}},
		},
		Engine:     ui.Engine{State: ui.EngineIdle, Detail: "Waiting for WoW."},
		Game:       ui.Game{Dir: `E:\World of Warcraft\_forever_`},
		AutoUpload: true,
		LiveUpload: true,
		ReportURL:  "https://foreverlogs.gg/reports/3228",
		Sites: []ui.Site{
			{
				Key: "main", Name: "Forever Logs", Host: "foreverlogs.gg", On: true, State: ui.SiteLive,
				Detail: i18n.T(lang, "site.live"), Mode: "live",
				Modes:     []ui.Option{{Value: "live", Label: i18n.T(lang, "site.mode.live")}, {Value: "after", Label: i18n.T(lang, "site.mode.after")}},
				ReportURL: "https://foreverlogs.gg/reports/3228",
			},
			{
				Key: "warcraftlogs", Name: "Warcraft Logs", Host: "forever.warcraftlogs.com", Via: "Archon App",
				Switch: true, On: true, State: ui.SiteUploading, Detail: i18n.T(lang, "site.wcl.uploading"),
				Hint: i18n.T(lang, "site.wcl.hint"), Mode: "after",
				Modes:     []ui.Option{{Value: "live", Label: i18n.T(lang, "site.mode.live")}, {Value: "after", Label: i18n.T(lang, "site.mode.after")}},
				ReportURL: "https://forever.warcraftlogs.com/reports/aBcD1234", At: now.Add(-26 * time.Hour),
				File: "WoWCombatLog-120526_201455.txt", Queued: 2,
			},
		},
		Folders: []ui.Folder{
			{
				Path:    `E:\World of Warcraft\_forever_`,
				Flavor:  "_forever_",
				Client:  "WoW Forever",
				Format:  "v22-cleu",
				Formats: formats,
				Sites:   []ui.Link{{Label: "foreverlogs.gg", URL: "https://foreverlogs.gg"}},
				Log: &ui.LogFile{
					Name:     `E:\World of Warcraft\_forever_\Logs\WoWCombatLog-120526_201455.txt`,
					Size:     48*mb + 210*1024,
					Modified: now.Add(-2 * time.Hour),
					Uploaded: 48*mb + 210*1024,
				},
				Forever: true,
				Addon:   ui.Addon{Installed: true, Version: "1.2.0"},
			},
			{
				Path:    `C:\Games\Turtle WoW`,
				Client:  "Vanilla 1.12a",
				Format:  "1.12a-cc-addon",
				Formats: formats,
				Sites:   []ui.Link{{Label: "vanilla.chronicleclassic.com", URL: "https://vanilla.chronicleclassic.com"}},
				Log: &ui.LogFile{
					Name:     `C:\Games\Turtle WoW\Logs\WoWCombatLog.txt`,
					Size:     212 * mb,
					Modified: now.Add(-50 * time.Hour),
					Uploaded: 212 * mb,
				},
			},
		},
		Guild: ui.Guild{
			Server:   "cr.danpiel.net",
			Conn:     ui.GuildConnected,
			Name:     "Danpiel",
			LastSync: now.Add(-2 * time.Minute),
			Features: []ui.Feature{
				{Key: "loot", On: true, At: now.Add(-3 * time.Minute), Count: 4},
				{Key: "roster", On: true, At: now.Add(-41 * time.Minute), Count: 2},
				{Key: "bank", On: true, At: now.Add(-26 * time.Hour), Count: 37},
				{Key: "calendar", On: true, At: now.Add(-2 * time.Hour), Count: 5},
				{Key: "events", On: false},
				{Key: "gamedata", On: true, At: now.Add(-7 * time.Minute), Count: 1284, Note: "gamedata_uploaded"},
			},
			AddonLatest: "1.3.0",
			AddonAuto:   true,
		},
	}
}

// demoFresh is the window right after the setup: the game was found, nothing is signed in yet.
func demoFresh(lang string, now time.Time) ui.State {
	s := demo(lang, now)
	s.Folders = s.Folders[:1]
	s.Folders[0].Log, s.Folders[0].Addon = nil, ui.Addon{}
	s.ReportURL = ""
	s.Chronicle.Connected, s.Chronicle.User, s.Chronicle.Guilds = false, "", nil
	s.Engine = ui.Engine{State: ui.EngineReconnect, Detail: "Not connected. Connect to Forever Logs to upload your logs."}
	s.Sites = []ui.Site{
		{
			Key: "main", Name: "Forever Logs", Host: "foreverlogs.gg", On: true, State: ui.SiteSignIn,
			Detail: i18n.T(lang, "site.signIn"), Mode: "live", Modes: s.Sites[0].Modes,
		},
		{
			Key: "warcraftlogs", Name: "Warcraft Logs", Host: "forever.warcraftlogs.com", Via: "Archon App",
			Switch: true, State: ui.SiteOff, Detail: i18n.T(lang, "site.wcl.off"),
		},
	}
	s.Guild.Conn, s.Guild.Name, s.Guild.LastSync = ui.GuildDisconnected, "", time.Time{}
	for i := range s.Guild.Features {
		s.Guild.Features[i] = ui.Feature{Key: s.Guild.Features[i].Key, On: true}
	}
	return s
}

// showWindow opens the settings window with the demo data and waits until it is closed. Only the language switch
// works; every other control does nothing.
func showWindow(lang string, fresh bool, page ui.Page) {
	state := demo
	if fresh {
		state = demoFresh
	}
	d := &demoWindow{state0: state, s: state(i18n.Normalize(lang), time.Now())}
	d.w = ui.NewWindow("CR Sidekick", d.state, d)
	d.w.Show(page)
	for d.w.IsOpen() {
		time.Sleep(200 * time.Millisecond)
	}
}

type demoWindow struct {
	ui.NoActions
	w      *ui.Window
	state0 func(string, time.Time) ui.State
	mu     sync.Mutex
	s      ui.State
}

func (d *demoWindow) state() ui.State {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.s
}

func (d *demoWindow) HideSetup() {
	d.mu.Lock()
	d.s.SetupHidden = true
	d.mu.Unlock()
	d.w.Refresh()
}

func (d *demoWindow) SetLanguage(lang string) {
	d.mu.Lock()
	d.s = d.state0(i18n.Normalize(lang), time.Now())
	d.mu.Unlock()
	d.w.Refresh()
}
