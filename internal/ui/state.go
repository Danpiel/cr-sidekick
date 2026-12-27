// Package ui is Sidekick's settings window: a dark, flat window in the guild site's colours, drawn with Gio
// (GPU, pure Go on Windows, no browser engine). It has three pages: combat logs, guild sync, and game & app.
//
// The window holds no settings of its own. The app gives it a State snapshot to draw and an Actions value to call;
// after any change the app calls Window.Refresh and the window asks for a fresh State. Actions are called on their
// own goroutine, so they may block (dialogs, network).
package ui

import "time"

// Page is one of the window's pages.
type Page int

// The window's pages, in sidebar order.
const (
	PageLogs Page = iota
	PageGuild
	PageApp
)

// State is everything the window shows.
type State struct {
	Lang          string // i18n language code
	Version       string // the running version, "dev" for a development build
	UpdateVersion string // a newer release, "" when up to date
	Updating      bool
	StartAtLogin  bool
	SelfUpdate    bool // Sidekick installs its own updates (not on macOS, where Sparkle does); shows AutoUpdate's switch
	AutoUpdate    bool // a newer version is installed by itself and Sidekick restarts

	Chronicle  Chronicle
	Engine     Engine
	AutoUpload bool // logs go up by themselves (the local switch, off until the user turns it on)
	// UploadDeclined: the user switched automatic uploads off, so the first steps do not ask for them.
	UploadDeclined bool
	LiveUpload     bool // stream the log to a live report on Forever Logs during the game
	ReportURL      string
	Sites          []Site // where the logs go, with what is happening at each
	Folders        []Folder
	Searching      bool // Sidekick is still looking for WoW on the disks
	Game           Game

	Guild Guild

	SetupHidden bool // the first steps were put away
}

// Game is the Launch game button on the Combat logs page.
type Game struct {
	Dir      string // the WoW folder the button starts; "" hides the button
	Running  bool   // the game is running, so there is nothing to start
	Starting bool   // a launch is under way: Battle.net may still be signing in
}

// The sites combat logs can go to.
const (
	TargetForeverLogs = "foreverlogs"
	TargetChronicle   = "chronicle"
)

// Chronicle is the site that receives the combat logs, Forever Logs or Chronicle, and the sign-in to it.
type Chronicle struct {
	Target    string   // TargetForeverLogs or TargetChronicle
	Targets   []Option // the choice of sites; fewer than two hides it
	Connected bool
	Pairing   bool   // a browser sign-in is waiting
	Code      string // the code shown while pairing; Forever Logs has none
	Message   string // the last sign-in outcome, in English from the app; shown under the account
	Site      string // the host logs go to, e.g. foreverlogs.gg
	User      string // the signed-in account, when the site names it
	// Guild is the Forever Logs guild reports are filed under, one of Guilds' values; "0" is a personal log.
	Guild  string
	Guilds []Option
}

// EngineState mirrors engine.State: what the uploader is doing.
type EngineState int

// The uploader's states, in engine.State's order.
const (
	EngineIdle EngineState = iota
	EngineNoLog
	EngineWaiting
	EngineRecording
	EngineFinalizing
	EngineUploading
	EngineUploaded
	EngineReconnect
)

// Engine is the uploader's status.
type Engine struct {
	State  EngineState
	Detail string // the engine's English sentence; translated when the language has it
}

// Folder is one watched WoW installation.
type Folder struct {
	Path    string
	Flavor  string // the flavor folder or realm, e.g. _forever_
	Client  string // what client it is, e.g. "WoW Forever"
	Format  string // the Chronicle log format, one of Formats' values
	Formats []Option
	Sites   []Link // Chronicle communities of this client
	Log     *LogFile
	Forever bool // a WoW Forever client: the guild addon belongs here
	Addon   Addon
}

// Option is a choice in a list: its value and label.
type Option struct{ Value, Label string }

// Link is a labelled URL.
type Link struct{ Label, URL string }

// LogFile is the newest combat log in a folder.
type LogFile struct {
	Name     string
	Size     int64
	Modified time.Time
	Uploaded int64 // bytes Sidekick has uploaded of it; -1 when it never saw it
}

// Addon is the guild addon in one Forever install.
type Addon struct {
	Installed bool
	Version   string
	Dev       bool // a development copy (link or git checkout): never replaced
	Busy      bool
	Staged    string // a newer version waits for the game to close, as the game needs a restart to load it
	Err       string
}

// GuildConn is the state of the sign-in to the guild site.
type GuildConn int

// The guild sign-in's states.
const (
	GuildDisconnected GuildConn = iota
	GuildPairing
	GuildConnected
	GuildNotOfficer
	GuildError
)

// Guild is the bridge to the guild site.
type Guild struct {
	Server        string // the site's host, e.g. cr.danpiel.net
	Conn          GuildConn
	Name          string // who is signed in
	Code          string // the code shown while pairing
	Err           string // the last error, English
	LastSync      time.Time
	Features      []Feature
	AddonLatest   string // the newest addon release, "" while unknown
	AddonChecking bool
	AddonAuto     bool // a newer release is installed by itself as soon as it is out
	// Member: connected as a guild member who is not an officer: raids, reserves and game data only.
	Member bool
}

// Feature is one thing the bridge carries, with its switch and what it moved last.
type Feature struct {
	Key   string // loot, roster, bank, calendar, events, gamedata
	On    bool
	At    time.Time // when data last moved; zero when never
	Count int
	Note  string
	Err   string
}

// Actions are what the window can ask the app to do.
type Actions interface {
	SetLanguage(lang string)
	SetStartAtLogin(on bool)
	SetAutoUpdate(on bool)
	InstallUpdate()
	OpenDiagnostics()
	OpenURL(url string)
	HideSetup()

	ConnectChronicle()
	CancelChronicle()
	DisconnectChronicle()
	ChronicleSettings()
	SetTarget(target string)
	SetGuild(id string)
	UploadNow()
	SetAutoUpload(on bool)
	SetLiveUpload(on bool)
	SetSite(key string, on bool)
	SetSiteMode(key, mode string)
	SiteAction(key, action string)
	LaunchGame()

	AddFolder()
	DetectFolders()
	RemoveFolder(path string)
	SetFormat(path, format string)

	ConnectGuild()
	CancelGuild()
	DisconnectGuild()
	SyncGuild()
	SetFeature(key string, on bool)
	InstallAddon(path string)
	SetAddonAuto(on bool)
}

// NoActions does nothing; it stands in for the app where the window is only drawn.
type NoActions struct{}

func (NoActions) SetLanguage(string)         {}
func (NoActions) SetStartAtLogin(bool)       {}
func (NoActions) SetAutoUpdate(bool)         {}
func (NoActions) InstallUpdate()             {}
func (NoActions) OpenDiagnostics()           {}
func (NoActions) OpenURL(string)             {}
func (NoActions) HideSetup()                 {}
func (NoActions) ConnectChronicle()          {}
func (NoActions) CancelChronicle()           {}
func (NoActions) DisconnectChronicle()       {}
func (NoActions) ChronicleSettings()         {}
func (NoActions) SetTarget(string)           {}
func (NoActions) SetGuild(string)            {}
func (NoActions) UploadNow()                 {}
func (NoActions) SetAutoUpload(bool)         {}
func (NoActions) SetLiveUpload(bool)         {}
func (NoActions) SetSite(string, bool)       {}
func (NoActions) SetSiteMode(string, string) {}
func (NoActions) SiteAction(string, string)  {}
func (NoActions) LaunchGame()                {}
func (NoActions) AddFolder()                 {}
func (NoActions) DetectFolders()             {}
func (NoActions) RemoveFolder(string)        {}
func (NoActions) SetFormat(string, string)   {}
func (NoActions) ConnectGuild()              {}
func (NoActions) CancelGuild()               {}
func (NoActions) DisconnectGuild()           {}
func (NoActions) SyncGuild()                 {}
func (NoActions) SetFeature(string, bool)    {}
func (NoActions) InstallAddon(string)        {}
func (NoActions) SetAddonAuto(bool)          {}

// SiteState is what is happening with the logs at one site.
type SiteState int

// The sites' states.
const (
	SiteOff       SiteState = iota // switched off
	SiteSignIn                     // something is needed from the user first: a sign-in, the site's app
	SiteReady                      // waiting for a log
	SiteWaiting                    // a log waits for something to get out of the way
	SiteUploading                  // a log is going up
	SiteLive                       // a live report is running
	SiteDone                       // the last log is on the site
	SiteError                      // the last upload failed
)

// Site is one place combat logs go to, and how they get there.
type Site struct {
	Key    string
	Name   string // Forever Logs, Warcraft Logs
	Host   string // foreverlogs.gg
	Via    string // the program that uploads for Sidekick, "" when Sidekick uploads itself
	Switch bool   // the site has its own on/off switch
	On     bool
	State  SiteState
	Chip   string // the state's label when the usual one does not fit; in the window's language
	Detail string // what is happening, in the window's language
	Hint   string // how the site is set up, shown while it is on
	// Mode is when the log goes there, one of Modes' values; no Modes means the site has no choice.
	Mode      string
	Modes     []Option
	ReportURL string    // the live report, else the last one
	At        time.Time // when that report was made; zero when unknown
	File      string    // the log in hand
	Queued    int       // logs waiting
	// Action is the site's own button, passed back to Actions.SiteAction; "" hides it.
	Action      string
	ActionLabel string
}
