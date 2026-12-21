package ui

import (
	"fmt"
	"image"
	"image/color"
	"path/filepath"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/Danpiel/cr-sidekick/internal/addon"
	"github.com/Danpiel/cr-sidekick/internal/i18n"
)

// recentWrite is how fresh a log's last write must be for the window to call it recording.
const recentWrite = 90 * time.Second

// ---- Combat logs -------------------------------------------------------------------------------------------------

func (u *UI) logsPage(s State) []layout.Widget {
	var cards []layout.Widget
	setup := false
	if steps := u.setupSteps(s); needsSetup(steps, s.SetupHidden) {
		setup = true
		cards = append(cards, func(gtx C) D { return u.setupCard(gtx, s, steps) })
	}
	// "Sign-in needed" is one of the first steps already.
	if !setup || s.Engine.State != EngineReconnect {
		cards = append(cards, func(gtx C) D { return u.statusCard(gtx, s) })
	}
	if len(s.Sites) > 0 {
		cards = append(cards, func(gtx C) D { return u.sitesCard(gtx, s) })
	}
	return append(cards,
		func(gtx C) D { return u.chronicleCard(gtx, s) },
		func(gtx C) D { return u.logFilesCard(gtx, s) },
	)
}

var stateKeys = [...]string{
	EngineIdle:       "state.idle",
	EngineNoLog:      "state.nolog",
	EngineWaiting:    "state.waiting",
	EngineRecording:  "state.recording",
	EngineFinalizing: "state.finalizing",
	EngineUploading:  "state.uploading",
	EngineUploaded:   "state.uploaded",
	EngineReconnect:  "state.reconnect",
}

func stateKey(s EngineState) string {
	if int(s) >= 0 && int(s) < len(stateKeys) {
		return stateKeys[s]
	}
	return stateKeys[EngineIdle]
}

// waitingForWoW is the engine's sentence for "nothing to do yet"; the window says what happens next instead.
const waitingForWoW = "Waiting for WoW."

func engineDetail(s State) string {
	switch {
	case s.Searching && len(s.Folders) == 0:
		return i18n.T(s.Lang, "setup.searching")
	case s.Engine.State != EngineIdle || s.Engine.Detail != waitingForWoW:
		return i18n.Sentence(s.Lang, s.Engine.Detail)
	case !s.AutoUpload:
		return i18n.T(s.Lang, "site.manual")
	}
	return i18n.T(s.Lang, "state.idleDetail")
}

func (u *UI) statusCard(gtx C, s State) D {
	L := s.Lang
	col := engineColor(s.Engine.State)
	return u.accentCard(gtx, col, func(gtx C) D {
		buttons := []layout.Widget{}
		if s.ReportURL != "" {
			buttons = append(buttons, func(gtx C) D {
				return u.button(gtx, "logs:report", btnSecondary, i18n.T(L, "logs.report"), true, func() { u.act.OpenURL(s.ReportURL) })
			})
		}
		// While the game is closed, starting it is the main action and Upload now steps back.
		launch := s.Game.Dir != "" && !s.Game.Running
		uploadStyle := btnPrimary
		if launch {
			uploadStyle = btnSecondary
		}
		buttons = append(buttons, func(gtx C) D {
			busy := s.Engine.State == EngineUploading || s.Engine.State == EngineFinalizing
			return u.button(gtx, "logs:upload", uploadStyle, i18n.T(L, "logs.upload"), s.Chronicle.Connected && !busy, u.act.UploadNow)
		})
		if launch {
			buttons = append(buttons, func(gtx C) D {
				label := i18n.T(L, "logs.launch")
				if s.Game.Starting {
					label = i18n.T(L, "logs.launching")
				}
				return u.button(gtx, "logs:launch", btnPrimary, label, !s.Game.Starting, u.act.LaunchGame)
			})
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D { return dot(gtx, col, 12) }),
			hspace(16),
			layout.Flexed(1, func(gtx C) D {
				return column(gtx, 4,
					func(gtx C) D { return u.text(gtx, 19, font.SemiBold, colText, i18n.T(L, stateKey(s.Engine.State))) },
					func(gtx C) D { return u.para(gtx, engineDetail(s)) },
				)
			}),
			hspace(16),
			layout.Rigid(func(gtx C) D { return row(gtx, 8, buttons...) }),
		)
	})
}

// chronicleCard is the site logs go to, Forever Logs or Chronicle, and the sign-in to it.
func (u *UI) chronicleCard(gtx C, s State) D {
	L, ch := s.Lang, s.Chronicle
	k := "chronicle."
	if ch.Target == TargetForeverLogs {
		k = "flogs."
	}
	var status layout.Widget
	switch {
	case ch.Connected:
		status = func(gtx C) D { return u.chip(gtx, i18n.T(L, "chronicle.connected"), colGood) }
	case ch.Pairing:
		status = func(gtx C) D { return u.chip(gtx, i18n.T(L, "chronicle.pairing"), colWarn) }
	default:
		status = func(gtx C) D { return u.chip(gtx, i18n.T(L, "chronicle.disconnected"), colMuted) }
	}
	return u.card(gtx, func(gtx C) D {
		body := []layout.Widget{
			func(gtx C) D { return u.cardTitle(gtx, i18n.T(L, k+"title"), status) },
		}
		if len(ch.Targets) > 1 {
			body = append(body, func(gtx C) D {
				return u.settingRow(gtx, i18n.T(L, "upload.target"), i18n.T(L, "upload.targetDesc"), nil, func(gtx C) D {
					return u.segmented(gtx, "chr:target", ch.Targets, ch.Target, u.act.SetTarget)
				})
			}, hline)
		}
		switch {
		case ch.Connected:
			text := i18n.T(L, k+"connectedText", ch.Site)
			if ch.Target == TargetForeverLogs && ch.User != "" {
				text = i18n.T(L, "flogs.connectedAs", ch.User, ch.Site)
			}
			body = append(body, func(gtx C) D { return u.para(gtx, text) })
			if ch.Target == TargetForeverLogs && len(ch.Guilds) > 0 {
				body = append(body,
					func(gtx C) D {
						return row(gtx, 8,
							func(gtx C) D { return u.text(gtx, 12.5, font.SemiBold, colDim, i18n.T(L, "flogs.guild")) },
							func(gtx C) D { return u.dropdown(gtx, "chr:guild", ch.Guilds, ch.Guild, u.act.SetGuild) },
						)
					},
					func(gtx C) D {
						if !u.open["chr:guild"] {
							return D{}
						}
						return u.dropdownList(gtx, "chr:guild", ch.Guilds, ch.Guild, u.act.SetGuild)
					})
			}
			body = append(body, func(gtx C) D {
				return row(gtx, 8,
					func(gtx C) D {
						return u.button(gtx, "chr:settings", btnSecondary, i18n.T(L, k+"settings"), true, u.act.ChronicleSettings)
					},
					func(gtx C) D {
						return u.button(gtx, "chr:disconnect", btnDanger, i18n.T(L, "chronicle.disconnect"), true, u.act.DisconnectChronicle)
					},
				)
			})
		case ch.Pairing:
			body = append(body,
				func(gtx C) D { return u.para(gtx, i18n.T(L, k+"pairingText")) },
				func(gtx C) D {
					cancel := func(gtx C) D {
						return u.button(gtx, "chr:cancel", btnSecondary, i18n.T(L, "common.cancel"), true, u.act.CancelChronicle)
					}
					if ch.Code == "" {
						return cancel(gtx)
					}
					return row(gtx, 12, func(gtx C) D { return u.code(gtx, ch.Code) }, cancel)
				})
		default:
			body = append(body,
				func(gtx C) D { return u.para(gtx, i18n.T(L, k+"disconnectedText")) },
				func(gtx C) D {
					return u.button(gtx, "chr:connect", btnPrimary, i18n.T(L, k+"connect"), true, u.act.ConnectChronicle)
				})
		}
		if ch.Message != "" {
			body = append(body, func(gtx C) D { return u.text(gtx, 12.5, font.Normal, colWarn, i18n.Sentence(L, ch.Message)) })
		}
		return column(gtx, 12, body...)
	})
}

// autoUploadRow is the switch over all sites: on, the logs go up by themselves.
func (u *UI) autoUploadRow(gtx C, s State) D {
	L := s.Lang
	var status layout.Widget
	if s.Chronicle.Connected && s.Chronicle.Target != TargetForeverLogs {
		status = func(gtx C) D {
			return u.link(gtx, "logs:autoSettings", i18n.T(L, "logs.autoSettings"), u.act.ChronicleSettings)
		}
	}
	return u.settingRow(gtx, i18n.T(L, "logs.auto"), i18n.T(L, "logs.autoDesc"), status, func(gtx C) D {
		return u.toggle(gtx, "logs:auto", s.AutoUpload, true, u.act.SetAutoUpload)
	})
}

func (u *UI) logFilesCard(gtx C, s State) D {
	L := s.Lang
	return u.card(gtx, func(gtx C) D {
		body := []layout.Widget{
			func(gtx C) D { return u.cardTitle(gtx, i18n.T(L, "logs.files"), nil) },
		}
		switch {
		case len(s.Folders) > 0:
		case s.Searching:
			body = append(body, func(gtx C) D { return u.para(gtx, i18n.T(L, "setup.searching")) })
		default:
			body = append(body,
				func(gtx C) D { return u.para(gtx, i18n.T(L, "logs.noFolders")) },
				func(gtx C) D {
					return u.button(gtx, "logs:detect", btnSecondary, i18n.T(L, "folders.detect"), true, u.act.DetectFolders)
				})
		}
		for i, f := range s.Folders {
			if i > 0 {
				body = append(body, hline)
			}
			f := f
			body = append(body, func(gtx C) D { return u.logRow(gtx, L, f) })
		}
		return column(gtx, 14, body...)
	})
}

func (u *UI) logRow(gtx C, L string, f Folder) D {
	var name, meta string
	chipText, chipCol := i18n.T(L, "log.none"), colDim
	if lf := f.Log; lf != nil {
		name = filepath.Join(filepath.Base(filepath.Dir(lf.Name)), filepath.Base(lf.Name))
		meta = sizeText(L, lf.Size) + " · " + i18n.T(L, "log.updated", ago(L, lf.Modified, gtx.Now))
		switch {
		case gtx.Now.Sub(lf.Modified) < recentWrite:
			chipText, chipCol = i18n.T(L, "log.recording"), colGood
		case lf.Uploaded >= lf.Size && lf.Size > 0:
			chipText, chipCol = i18n.T(L, "log.uploaded"), colBlue
		case lf.Uploaded > 0:
			chipText, chipCol = i18n.T(L, "log.newData"), colWarn
		default:
			chipText, chipCol = i18n.T(L, "log.notUploaded"), colMuted
		}
	} else {
		meta = i18n.T(L, "log.noneHint")
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx C) D {
			return column(gtx, 3,
				func(gtx C) D { return u.line(gtx, 14, font.SemiBold, colText, folderTitle(f)) },
				func(gtx C) D {
					if name == "" {
						return u.line(gtx, 12.5, font.Normal, colMuted, f.Path)
					}
					return u.line(gtx, 12.5, font.Normal, colMuted, name)
				},
				func(gtx C) D { return u.line(gtx, 12.5, font.Normal, colDim, meta) },
			)
		}),
		hspace(16),
		layout.Rigid(func(gtx C) D { return u.chip(gtx, chipText, chipCol) }),
	)
}

func folderTitle(f Folder) string {
	switch {
	case f.Client != "" && f.Flavor != "":
		return f.Client + " · " + f.Flavor
	case f.Client != "":
		return f.Client
	case f.Flavor != "":
		return f.Flavor
	}
	return f.Path
}

// ---- Guild sync --------------------------------------------------------------------------------------------------

func (u *UI) guildPage(s State) []layout.Widget {
	return []layout.Widget{
		func(gtx C) D { return u.guildConnCard(gtx, s) },
		func(gtx C) D { return u.featuresCard(gtx, s) },
		func(gtx C) D { return u.addonCard(gtx, s) },
		func(gtx C) D { return u.bridgeCard(gtx, s) },
	}
}

func (u *UI) guildConnCard(gtx C, s State) D {
	L, g := s.Lang, s.Guild
	col := guildColor(g.Conn)
	chipKey := map[GuildConn]string{
		GuildDisconnected: "guild.disconnected",
		GuildPairing:      "guild.pairing",
		GuildConnected:    "guild.connected",
		GuildNotOfficer:   "guild.notOfficer",
		GuildError:        "guild.error",
	}[g.Conn]
	status := func(gtx C) D { return u.chip(gtx, i18n.T(L, chipKey), col) }
	open := func(gtx C) D {
		return u.button(gtx, "guild:open", btnGhost, i18n.T(L, "guild.openSite"), true, func() { u.act.OpenURL("https://" + g.Server) })
	}
	return u.accentCard(gtx, col, func(gtx C) D {
		body := []layout.Widget{
			func(gtx C) D { return u.cardTitle(gtx, g.Server, status) },
		}
		switch g.Conn {
		case GuildConnected:
			body = append(body,
				func(gtx C) D {
					line := i18n.T(L, "guild.signedIn", g.Name)
					if !g.LastSync.IsZero() {
						line += " · " + i18n.T(L, "guild.lastSync", ago(L, g.LastSync, gtx.Now))
					}
					return u.para(gtx, line)
				},
				func(gtx C) D {
					if !g.Member {
						return D{}
					}
					return u.text(gtx, 13, font.Normal, colMuted, i18n.T(L, "guild.memberText"))
				},
				func(gtx C) D {
					return row(gtx, 8,
						func(gtx C) D {
							return u.button(gtx, "guild:sync", btnPrimary, i18n.T(L, "guild.syncNow"), true, u.act.SyncGuild)
						},
						open,
						func(gtx C) D {
							return u.button(gtx, "guild:disconnect", btnDanger, i18n.T(L, "guild.disconnect"), true, u.act.DisconnectGuild)
						},
					)
				})
		case GuildPairing:
			body = append(body,
				func(gtx C) D { return u.para(gtx, i18n.T(L, "guild.pairingText", g.Server)) },
				func(gtx C) D {
					return row(gtx, 12,
						func(gtx C) D { return u.code(gtx, g.Code) },
						func(gtx C) D {
							return u.button(gtx, "guild:cancel", btnSecondary, i18n.T(L, "common.cancel"), true, u.act.CancelGuild)
						},
					)
				})
		case GuildNotOfficer, GuildError:
			msg := i18n.T(L, "guild.notOfficerText")
			if g.Conn == GuildError {
				msg = reasonText(L, g.Err)
			}
			body = append(body,
				func(gtx C) D { return u.text(gtx, 13, font.Normal, col, msg) },
				func(gtx C) D {
					return row(gtx, 8,
						func(gtx C) D {
							return u.button(gtx, "guild:retry", btnSecondary, i18n.T(L, "guild.retry"), true, u.act.SyncGuild)
						},
						func(gtx C) D {
							return u.button(gtx, "guild:disconnect", btnDanger, i18n.T(L, "guild.disconnect"), true, u.act.DisconnectGuild)
						},
					)
				})
		default:
			body = append(body,
				func(gtx C) D { return u.para(gtx, i18n.T(L, "guild.disconnectedText")) },
				func(gtx C) D {
					if g.Err == "" {
						return D{}
					}
					return u.text(gtx, 12.5, font.Normal, colWarn, reasonText(L, g.Err))
				},
				func(gtx C) D {
					return row(gtx, 8,
						func(gtx C) D {
							return u.button(gtx, "guild:connect", btnPrimary, i18n.T(L, "guild.connect", g.Server), true, u.act.ConnectGuild)
						},
						open,
					)
				})
		}
		return column(gtx, 12, body...)
	})
}

// featureDirs says which way each feature's data moves.
var featureDirs = map[string]string{
	"loot":     "dir.both",
	"roster":   "dir.toSite",
	"bank":     "dir.toSite",
	"calendar": "dir.toSite",
	"events":   "dir.toGame",
	"gamedata": "dir.toSite",
}

func (u *UI) featuresCard(gtx C, s State) D {
	L := s.Lang
	return u.card(gtx, func(gtx C) D {
		body := []layout.Widget{
			func(gtx C) D { return u.cardTitle(gtx, i18n.T(L, "features.title"), nil) },
			func(gtx C) D { return u.para(gtx, i18n.T(L, "features.text")) },
		}
		for _, f := range s.Guild.Features {
			f := f
			body = append(body, hline, func(gtx C) D { return u.featureRow(gtx, L, f) })
		}
		return column(gtx, 14, body...)
	})
}

func (u *UI) featureRow(gtx C, L string, f Feature) D {
	status := func(gtx C) D {
		switch {
		case f.Err != "":
			return u.text(gtx, 12.5, font.Normal, colBad, reasonText(L, f.Err))
		case !f.On:
			return u.text(gtx, 12.5, font.Normal, colDim, i18n.T(L, "feature.off"))
		case f.At.IsZero():
			return u.text(gtx, 12.5, font.Normal, colDim, i18n.T(L, "feature.never"))
		}
		line := i18n.T(L, "feature.last", ago(L, f.At, gtx.Now))
		if note := noteText(L, f.Key, f.Note, f.Count); note != "" {
			line += " · " + note
		}
		return u.text(gtx, 12.5, font.Normal, colDim, line)
	}
	title := func(gtx C) D {
		return row(gtx, 10,
			func(gtx C) D { return u.text(gtx, 14, font.SemiBold, colText, i18n.T(L, "feature."+f.Key)) },
			func(gtx C) D { return u.chip(gtx, i18n.T(L, featureDirs[f.Key]), colPurple) },
		)
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx C) D { return flowIcon(gtx, featureDirs[f.Key], f.On) }),
		hspace(14),
		layout.Flexed(1, func(gtx C) D {
			return column(gtx, 3,
				title,
				func(gtx C) D { return u.para(gtx, i18n.T(L, "feature."+f.Key+".desc")) },
				status,
			)
		}),
		hspace(16),
		layout.Rigid(func(gtx C) D {
			return u.toggle(gtx, "feature:"+f.Key, f.On, true, func(on bool) { u.act.SetFeature(f.Key, on) })
		}),
	)
}

func (u *UI) addonCard(gtx C, s State) D {
	L, g := s.Lang, s.Guild
	right := func(gtx C) D {
		switch {
		case g.AddonChecking:
			return u.text(gtx, 12.5, font.Normal, colDim, i18n.T(L, "addon.checking"))
		case g.AddonLatest != "":
			return u.text(gtx, 12.5, font.Normal, colDim, i18n.T(L, "addon.latest", g.AddonLatest))
		}
		return D{}
	}
	return u.card(gtx, func(gtx C) D {
		body := []layout.Widget{
			func(gtx C) D { return u.cardTitle(gtx, i18n.T(L, "addon.title"), right) },
			func(gtx C) D { return u.para(gtx, i18n.T(L, "addon.text")) },
			func(gtx C) D { return u.addonAutoRow(gtx, L, g.AddonAuto) },
		}
		n := 0
		for _, f := range s.Folders {
			if !f.Forever {
				continue
			}
			f := f
			n++
			body = append(body, hline, func(gtx C) D { return u.addonRow(gtx, L, f, g.AddonLatest) })
		}
		if n == 0 && !s.Searching {
			body = append(body, func(gtx C) D { return u.text(gtx, 13, font.Normal, colWarn, i18n.T(L, "addon.noForever")) })
		}
		return column(gtx, 14, body...)
	})
}

// addonAutoRow is the switch for the addon's automatic updates.
func (u *UI) addonAutoRow(gtx C, L string, on bool) D {
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx C) D {
			return column(gtx, 3,
				func(gtx C) D { return u.line(gtx, 14, font.SemiBold, colText, i18n.T(L, "addon.auto")) },
				func(gtx C) D { return u.para(gtx, i18n.T(L, "addon.autoDesc")) },
			)
		}),
		hspace(16),
		layout.Rigid(func(gtx C) D {
			return u.toggle(gtx, "addon:auto", on, true, func(on bool) { u.act.SetAddonAuto(on) })
		}),
	)
}

// addonRow is the addon in one Forever folder, with the version that waits for the game to close, if any.
func (u *UI) addonRow(gtx C, L string, f Folder, latest string) D {
	a := f.Addon
	id := "addon:" + f.Path
	newer := a.Installed && latest != "" && addon.Newer(latest, a.Version)
	var action layout.Widget
	switch {
	case a.Busy:
		action = func(gtx C) D { return u.button(gtx, id, btnSecondary, i18n.T(L, "addon.installing"), false, nil) }
	case a.Dev:
		action = func(gtx C) D { return u.chip(gtx, i18n.T(L, "addon.dev"), colPurple) }
	case !a.Installed:
		action = func(gtx C) D {
			return u.button(gtx, id, btnPrimary, i18n.T(L, "addon.install"), latest != "", func() { u.act.InstallAddon(f.Path) })
		}
	case newer:
		action = func(gtx C) D {
			return u.button(gtx, id, btnPrimary, i18n.T(L, "addon.update", latest), true, func() { u.act.InstallAddon(f.Path) })
		}
	default:
		action = func(gtx C) D { return u.chip(gtx, i18n.T(L, "addon.upToDate"), colGood) }
	}
	state := i18n.T(L, "addon.missing")
	stateCol := colDim
	if a.Installed {
		state, stateCol = i18n.T(L, "addon.installed", a.Version), colMuted
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx C) D {
			return column(gtx, 3,
				func(gtx C) D { return u.line(gtx, 14, font.SemiBold, colText, folderTitle(f)) },
				func(gtx C) D { return u.line(gtx, 12.5, font.Normal, stateCol, state) },
				func(gtx C) D {
					if a.Staged == "" || a.Dev || a.Busy {
						return D{}
					}
					return u.text(gtx, 12.5, font.Normal, colDim, i18n.T(L, "addon.waiting", a.Staged))
				},
				func(gtx C) D {
					if a.Err == "" {
						return D{}
					}
					return u.text(gtx, 12.5, font.Normal, colBad, i18n.Sentence(L, a.Err))
				},
			)
		}),
		hspace(16),
		layout.Rigid(action),
	)
}

// bridgeCard shows how the data moves: the site, Sidekick and the addon.
func (u *UI) bridgeCard(gtx C, s State) D {
	L := s.Lang
	box := func(title, sub string, accent bool) layout.Widget {
		return func(gtx C) D {
			return layout.Stack{Alignment: layout.Center}.Layout(gtx,
				layout.Expanded(func(gtx C) D {
					sz := gtx.Constraints.Min
					r := gtx.Dp(10)
					fill(gtx, sz, r, colPanel2)
					border := colLine2
					if accent {
						border = alpha(colGold, 0x80)
					}
					stroke(gtx, sz, r, float32(gtx.Dp(1)), border)
					return D{Size: sz}
				}),
				layout.Stacked(func(gtx C) D {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return layout.UniformInset(12).Layout(gtx, func(gtx C) D {
						return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(func(gtx C) D { return u.line(gtx, 14, font.SemiBold, colText, title) }),
							vspace(2),
							layout.Rigid(func(gtx C) D { return u.line(gtx, 12, font.Normal, colDim, sub) }),
						)
					})
				}),
			)
		}
	}
	arrow := func(gtx C) D {
		return layout.Inset{Left: 8, Right: 8}.Layout(gtx, func(gtx C) D { return doubleArrow(gtx, gtx.Dp(34), colGold) })
	}
	return u.card(gtx, func(gtx C) D {
		return column(gtx, 14,
			func(gtx C) D { return u.cardTitle(gtx, i18n.T(L, "bridge.title"), nil) },
			func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, box(s.Guild.Server, i18n.T(L, "bridge.site"), false)),
					layout.Rigid(arrow),
					layout.Flexed(1, box("Sidekick", i18n.T(L, "bridge.app"), true)),
					layout.Rigid(arrow),
					layout.Flexed(1, box(i18n.T(L, "bridge.addon"), i18n.T(L, "bridge.game"), false)),
				)
			},
			func(gtx C) D { return u.para(gtx, i18n.T(L, "bridge.text")) },
		)
	})
}

// ---- Game & app --------------------------------------------------------------------------------------------------

func (u *UI) appPage(s State) []layout.Widget {
	return []layout.Widget{
		func(gtx C) D { return u.foldersCard(gtx, s) },
		func(gtx C) D { return u.settingsCard(gtx, s) },
	}
}

func (u *UI) foldersCard(gtx C, s State) D {
	L := s.Lang
	actions := func(gtx C) D {
		return row(gtx, 8,
			func(gtx C) D {
				return u.button(gtx, "folders:detect", btnSecondary, i18n.T(L, "folders.detect"), true, u.act.DetectFolders)
			},
			func(gtx C) D {
				return u.button(gtx, "folders:add", btnSecondary, i18n.T(L, "folders.add"), true, u.act.AddFolder)
			},
		)
	}
	return u.card(gtx, func(gtx C) D {
		body := []layout.Widget{
			func(gtx C) D { return u.cardTitle(gtx, i18n.T(L, "folders.title"), actions) },
		}
		if len(s.Folders) == 0 {
			none := i18n.T(L, "folders.none")
			if s.Searching {
				none = i18n.T(L, "setup.searching")
			}
			body = append(body, func(gtx C) D { return u.para(gtx, none) })
		}
		for _, f := range s.Folders {
			f := f
			body = append(body, hline, func(gtx C) D { return u.folderRow(gtx, L, f) })
		}
		return column(gtx, 14, body...)
	})
}

func (u *UI) folderRow(gtx C, L string, f Folder) D {
	head := layout.Flex{Alignment: layout.Middle}
	return column(gtx, 10,
		func(gtx C) D {
			return head.Layout(gtx,
				layout.Flexed(1, func(gtx C) D {
					return column(gtx, 3,
						func(gtx C) D { return u.line(gtx, 14, font.SemiBold, colText, folderTitle(f)) },
						func(gtx C) D { return u.line(gtx, 12.5, font.Normal, colMuted, f.Path) },
					)
				}),
				hspace(16),
				layout.Rigid(func(gtx C) D {
					return u.button(gtx, "folder:remove:"+f.Path, btnDanger, i18n.T(L, "folders.remove"), true, func() { u.act.RemoveFolder(f.Path) })
				}),
			)
		},
		func(gtx C) D {
			ws := []layout.Widget{
				func(gtx C) D { return u.text(gtx, 12.5, font.SemiBold, colDim, i18n.T(L, "folders.format")) },
				func(gtx C) D {
					return u.dropdown(gtx, "folder:format:"+f.Path, f.Formats, f.Format, func(v string) { u.act.SetFormat(f.Path, v) })
				},
			}
			for i, site := range f.Sites {
				site := site
				if i == 0 {
					ws = append(ws, func(gtx C) D {
						return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
							return u.text(gtx, 12.5, font.SemiBold, colDim, i18n.T(L, "folders.site"))
						})
					})
				}
				ws = append(ws, func(gtx C) D {
					return u.link(gtx, fmt.Sprintf("folder:site:%s:%d", f.Path, i), site.Label, func() { u.act.OpenURL(site.URL) })
				})
			}
			return row(gtx, 8, ws...)
		},
		func(gtx C) D {
			if !u.open["folder:format:"+f.Path] {
				return D{}
			}
			return u.dropdownList(gtx, "folder:format:"+f.Path, f.Formats, f.Format, func(v string) { u.act.SetFormat(f.Path, v) })
		},
	)
}

func (u *UI) settingsCard(gtx C, s State) D {
	L := s.Lang
	langs := make([]Option, 0, len(i18n.Languages))
	for _, l := range i18n.Languages {
		langs = append(langs, Option{Value: l.Code, Label: l.Name})
	}
	update := func(gtx C) D {
		switch {
		case s.Updating:
			return u.button(gtx, "app:update", btnPrimary, i18n.T(L, "app.updating"), false, nil)
		case s.UpdateVersion != "":
			return u.button(gtx, "app:update", btnPrimary, i18n.T(L, "app.update", s.UpdateVersion), true, u.act.InstallUpdate)
		}
		return u.chip(gtx, i18n.T(L, "app.upToDate"), colGood)
	}
	updateDesc := i18n.T(L, "app.updatesDesc", versionText(L, s.Version))
	rows := []layout.Widget{
		func(gtx C) D { return u.cardTitle(gtx, i18n.T(L, "app.settings"), nil) },
		func(gtx C) D {
			return u.settingRow(gtx, i18n.T(L, "app.language"), i18n.T(L, "app.languageDesc"), nil, func(gtx C) D {
				return u.segmented(gtx, "app:lang", langs, i18n.Normalize(L), u.act.SetLanguage)
			})
		},
		hline,
		func(gtx C) D {
			return u.settingRow(gtx, i18n.T(L, "app.startup"), i18n.T(L, "app.startupDesc"), nil, func(gtx C) D {
				return u.toggle(gtx, "app:startup", s.StartAtLogin, true, u.act.SetStartAtLogin)
			})
		},
		hline,
		func(gtx C) D { return u.settingRow(gtx, i18n.T(L, "app.updates"), updateDesc, nil, update) },
	}
	if s.SelfUpdate {
		rows = append(rows, hline, func(gtx C) D {
			return u.settingRow(gtx, i18n.T(L, "app.autoUpdate"), i18n.T(L, "app.autoUpdateDesc"), nil, func(gtx C) D {
				return u.toggle(gtx, "app:autoupdate", s.AutoUpdate, true, u.act.SetAutoUpdate)
			})
		})
	}
	rows = append(rows, hline, func(gtx C) D {
		return u.settingRow(gtx, i18n.T(L, "app.diag"), i18n.T(L, "app.diagDesc"), nil, func(gtx C) D {
			return u.button(gtx, "app:diag", btnSecondary, i18n.T(L, "app.diagOpen"), true, u.act.OpenDiagnostics)
		})
	})
	return u.card(gtx, func(gtx C) D { return column(gtx, 14, rows...) })
}

// ---- Pieces ------------------------------------------------------------------------------------------------------

// accentCard is a card whose border and wash take a status colour.
func (u *UI) accentCard(gtx C, col color.NRGBA, w layout.Widget) D {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	return layout.Stack{}.Layout(gtx,
		layout.Expanded(func(gtx C) D {
			sz := gtx.Constraints.Min
			r := gtx.Dp(12)
			fill(gtx, sz, r, colPanel)
			defer clip.UniformRRect(image.Rectangle{Max: sz}, r).Push(gtx.Ops).Pop()
			paint.LinearGradientOp{
				Stop1: f32.Pt(0, 0), Color1: alpha(col, 0x0c),
				Stop2: f32.Pt(float32(sz.X), 0), Color2: alpha(col, 0),
			}.Add(gtx.Ops)
			paint.PaintOp{}.Add(gtx.Ops)
			stroke(gtx, sz, r, float32(gtx.Dp(1)), alpha(col, 0x55))
			return D{Size: sz}
		}),
		layout.Stacked(func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return layout.UniformInset(18).Layout(gtx, w)
		}),
	)
}

// code shows a sign-in code in large gold letters.
func (u *UI) code(gtx C, code string) D {
	gtx.Constraints.Min = image.Point{}
	return layout.Stack{}.Layout(gtx,
		layout.Expanded(func(gtx C) D {
			sz := gtx.Constraints.Min
			r := gtx.Dp(8)
			fill(gtx, sz, r, colChip)
			stroke(gtx, sz, r, float32(gtx.Dp(1)), alpha(colGold, 0x66))
			return D{Size: sz}
		}),
		layout.Stacked(func(gtx C) D {
			return layout.Inset{Top: 6, Bottom: 6, Left: 16, Right: 16}.Layout(gtx, func(gtx C) D {
				return u.mono(gtx, 22, colGold, code)
			})
		}),
	)
}

// dropdown shows the selected option with a chevron; a click opens or closes its list (dropdownList).
func (u *UI) dropdown(gtx C, id string, options []Option, selected string, pick func(string)) D {
	gtx.Constraints.Min = image.Point{}
	label := selected
	for _, o := range options {
		if o.Value == selected {
			label = o.Label
		}
	}
	if label == "" {
		label = "—"
	}
	c := u.clickable(id)
	for c.Clicked(gtx) {
		u.open[id] = !u.open[id]
	}
	open := u.open[id]
	return c.Layout(gtx, func(gtx C) D {
		border := colLine2
		if open || c.Hovered() {
			border = colGold
		}
		return layout.Stack{}.Layout(gtx,
			layout.Expanded(func(gtx C) D {
				sz := gtx.Constraints.Min
				r := gtx.Dp(7)
				fill(gtx, sz, r, colPanel2)
				stroke(gtx, sz, r, float32(gtx.Dp(1)), border)
				defer clip.Rect{Max: sz}.Push(gtx.Ops).Pop()
				pointer.CursorPointer.Add(gtx.Ops)
				return D{Size: sz}
			}),
			layout.Stacked(func(gtx C) D {
				return layout.Inset{Top: 5, Bottom: 5, Left: 12, Right: 10}.Layout(gtx, func(gtx C) D {
					return row(gtx, 10,
						func(gtx C) D { return u.text(gtx, 13, font.SemiBold, colText, label) },
						func(gtx C) D { return chevron(gtx, open, colMuted) },
					)
				})
			}),
		)
	})
}

// dropdownList is an open dropdown's options, laid out inline below it.
func (u *UI) dropdownList(gtx C, id string, options []Option, selected string, pick func(string)) D {
	gtx.Constraints.Min = image.Point{}
	if max := gtx.Dp(360); gtx.Constraints.Max.X > max {
		gtx.Constraints.Max.X = max
	}
	return layout.Stack{}.Layout(gtx,
		layout.Expanded(func(gtx C) D {
			sz := gtx.Constraints.Min
			r := gtx.Dp(9)
			fill(gtx, sz, r, colPanel2)
			stroke(gtx, sz, r, float32(gtx.Dp(1)), colLine2)
			return D{Size: sz}
		}),
		layout.Stacked(func(gtx C) D {
			return layout.UniformInset(4).Layout(gtx, func(gtx C) D {
				children := make([]layout.FlexChild, 0, len(options))
				for _, o := range options {
					o := o
					children = append(children, layout.Rigid(func(gtx C) D {
						c := u.clickable(id + ":" + o.Value)
						for c.Clicked(gtx) {
							u.open[id] = false
							if o.Value != selected {
								u.run(func() { pick(o.Value) })
							}
						}
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						return c.Layout(gtx, func(gtx C) D {
							on := o.Value == selected
							fg := colMuted
							switch {
							case on:
								fg = colGold
							case c.Hovered():
								fg = colText
							}
							return layout.Stack{}.Layout(gtx,
								layout.Expanded(func(gtx C) D {
									sz := gtx.Constraints.Min
									switch {
									case on:
										fill(gtx, sz, gtx.Dp(7), colGoldSoft)
									case c.Hovered():
										fill(gtx, sz, gtx.Dp(7), colHover)
									}
									defer clip.Rect{Max: sz}.Push(gtx.Ops).Pop()
									pointer.CursorPointer.Add(gtx.Ops)
									return D{Size: sz}
								}),
								layout.Stacked(func(gtx C) D {
									gtx.Constraints.Min.X = gtx.Constraints.Max.X
									return layout.Inset{Top: 6, Bottom: 6, Left: 10, Right: 10}.Layout(gtx, func(gtx C) D {
										return u.line(gtx, 13, font.SemiBold, fg, o.Label)
									})
								}),
							)
						})
					}))
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
			})
		}),
	)
}

func chevron(gtx C, up bool, col color.NRGBA) D {
	w, h := float32(gtx.Dp(9)), float32(gtx.Dp(5))
	var p clip.Path
	p.Begin(gtx.Ops)
	if up {
		p.MoveTo(f32.Pt(0, h))
		p.LineTo(f32.Pt(w/2, 0))
		p.LineTo(f32.Pt(w, h))
	} else {
		p.MoveTo(f32.Pt(0, 0))
		p.LineTo(f32.Pt(w/2, h))
		p.LineTo(f32.Pt(w, 0))
	}
	paint.FillShape(gtx.Ops, col, clip.Stroke{Path: p.End(), Width: float32(gtx.Dp(1.6))}.Op())
	return D{Size: image.Pt(int(w)+1, int(h)+1)}
}

// doubleArrow is a ↔ arrow w pixels long.
func doubleArrow(gtx C, w int, col color.NRGBA) D {
	h := gtx.Dp(12)
	y := float32(h) / 2
	a := float32(gtx.Dp(5))
	fw := float32(w)
	var p clip.Path
	p.Begin(gtx.Ops)
	p.MoveTo(f32.Pt(1, y))
	p.LineTo(f32.Pt(fw-1, y))
	p.MoveTo(f32.Pt(a+1, y-a))
	p.LineTo(f32.Pt(1, y))
	p.LineTo(f32.Pt(a+1, y+a))
	p.MoveTo(f32.Pt(fw-a-1, y-a))
	p.LineTo(f32.Pt(fw-1, y))
	p.LineTo(f32.Pt(fw-a-1, y+a))
	paint.FillShape(gtx.Ops, col, clip.Stroke{Path: p.End(), Width: float32(gtx.Dp(1.6))}.Op())
	return D{Size: image.Pt(w, h)}
}

// ---- Formatting --------------------------------------------------------------------------------------------------

// ago says how long ago t was, briefly: "12 s ago", "5 min ago", then a date.
func ago(L string, t, now time.Time) string {
	if t.IsZero() {
		return i18n.T(L, "time.never")
	}
	d := now.Sub(t)
	switch {
	case d < 10*time.Second:
		return i18n.T(L, "time.now")
	case d < time.Minute:
		return i18n.T(L, "time.sec", int(d/time.Second))
	case d < time.Hour:
		return i18n.T(L, "time.min", int(d/time.Minute))
	case d < 24*time.Hour:
		return i18n.T(L, "time.hour", int(d/time.Hour))
	case d < 7*24*time.Hour:
		return i18n.T(L, "time.day", int(d/(24*time.Hour)))
	}
	if i18n.Normalize(L) == i18n.Russian {
		return t.Local().Format("02.01.2006")
	}
	return t.Local().Format("Jan 2, 2006")
}

// sizeText is a file size in KB, MB or GB with one decimal.
func sizeText(L string, n int64) string {
	units := []string{"size.b", "size.kb", "size.mb", "size.gb"}
	v := float64(n)
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	s := fmt.Sprintf("%.1f", v)
	if i == 0 {
		s = fmt.Sprintf("%d", n)
	}
	if i18n.Normalize(L) == i18n.Russian {
		s = strings.Replace(s, ".", ",", 1)
	}
	return s + " " + i18n.T(L, units[i])
}

// reasonText words a machine reason ("offline", "http:502", "wrong_guild:Name") in the language; anything else is
// taken as one of the app's English sentences.
func reasonText(L, s string) string {
	reason, detail, _ := strings.Cut(s, ":")
	key := "reason." + reason
	if !i18n.Has(i18n.English, key) {
		return i18n.Sentence(L, s)
	}
	t := i18n.T(L, key)
	if strings.Contains(t, "%s") {
		return fmt.Sprintf(t, detail)
	}
	return t
}

// noteText says what a feature last moved: count with the note's plural noun ("4 awards sent to the site"), or the
// note alone when it has no count ("the site already had a newer bank").
func noteText(L, feature, note string, count int) string {
	switch {
	case note != "" && i18n.Has(i18n.English, "note."+note):
		return i18n.T(L, "note."+note)
	case note != "" && i18n.Has(i18n.English, "note."+note+".one"):
		return i18n.N(L, count, "note."+note)
	case count > 0:
		return i18n.N(L, count, "unit."+feature)
	}
	return ""
}

// ---- Where the logs go -------------------------------------------------------------------------------------------

var siteChips = [...]struct {
	key string
	col color.NRGBA
}{
	SiteOff:       {"site.state.off", colDim},
	SiteSignIn:    {"site.state.signIn", colWarn},
	SiteReady:     {"site.state.ready", colMuted},
	SiteWaiting:   {"site.state.waiting", colWarn},
	SiteUploading: {"site.state.uploading", colBlue},
	SiteLive:      {"site.state.live", colGood},
	SiteDone:      {"site.state.done", colBlue},
	SiteError:     {"site.state.error", colBad},
}

// sitesCard lists every site the logs go to: whether it is on, when the log goes there (live or after the game),
// what is happening now, and the report.
func (u *UI) sitesCard(gtx C, s State) D {
	if len(s.Sites) == 0 {
		return D{}
	}
	L := s.Lang
	return u.card(gtx, func(gtx C) D {
		body := []layout.Widget{
			func(gtx C) D { return u.cardTitle(gtx, i18n.T(L, "site.title"), nil) },
			func(gtx C) D { return u.para(gtx, i18n.T(L, "site.desc")) },
			hline,
			func(gtx C) D { return u.autoUploadRow(gtx, s) },
		}
		for _, site := range s.Sites {
			site := site
			body = append(body, hline, func(gtx C) D { return u.siteRow(gtx, L, site) })
		}
		return column(gtx, 14, body...)
	})
}

func (u *UI) siteRow(gtx C, L string, site Site) D {
	chip := siteChips[SiteOff]
	if int(site.State) >= 0 && int(site.State) < len(siteChips) {
		chip = siteChips[site.State]
	}
	chipText := site.Chip
	if chipText == "" {
		chipText = i18n.T(L, chip.key)
	}
	id := "site:" + site.Key
	head := func(gtx C) D {
		name := site.Host
		if site.Via != "" {
			name += " · " + i18n.T(L, "site.via", site.Via)
		}
		children := []layout.FlexChild{
			layout.Rigid(func(gtx C) D { return dot(gtx, chip.col, 9) }),
			hspace(10),
			layout.Flexed(1, func(gtx C) D {
				return column(gtx, 2,
					func(gtx C) D { return u.line(gtx, 14, font.SemiBold, colText, site.Name) },
					func(gtx C) D { return u.line(gtx, 12.5, font.Normal, colDim, name) },
				)
			}),
			hspace(12),
			layout.Rigid(func(gtx C) D { return u.chip(gtx, chipText, chip.col) }),
		}
		if site.Switch {
			children = append(children, hspace(12), layout.Rigid(func(gtx C) D {
				return u.toggle(gtx, id+":on", site.On, true, func(on bool) { u.act.SetSite(site.Key, on) })
			}))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
	}
	rows := []layout.Widget{head}
	// What is happening: the sentence, then the log in hand, the queue and the report's age.
	detail := site.Detail
	var facts []string
	if site.File != "" {
		facts = append(facts, site.File)
	}
	if site.Queued > 1 || (site.Queued == 1 && site.File == "") {
		facts = append(facts, i18n.T(L, "site.queued", site.Queued))
	}
	if site.ReportURL != "" && !site.At.IsZero() && site.State != SiteLive {
		facts = append(facts, i18n.T(L, "site.reportAt", ago(L, site.At, gtx.Now)))
	}
	if detail != "" {
		col := colMuted
		if site.State == SiteError {
			col = colBad
		}
		rows = append(rows, func(gtx C) D { return u.text(gtx, 13, font.Normal, col, detail) })
	}
	if len(facts) > 0 {
		rows = append(rows, func(gtx C) D { return u.line(gtx, 12.5, font.Normal, colDim, strings.Join(facts, " · ")) })
	}
	if !site.On {
		return column(gtx, 8, rows...)
	}
	var controls []layout.Widget
	if len(site.Modes) > 1 {
		controls = append(controls, func(gtx C) D {
			return u.segmented(gtx, id+":mode", site.Modes, site.Mode, func(mode string) { u.act.SetSiteMode(site.Key, mode) })
		})
	}
	if site.ReportURL != "" {
		label := i18n.T(L, "site.report")
		if site.State == SiteLive {
			label = i18n.T(L, "site.reportLive")
		}
		controls = append(controls, func(gtx C) D {
			return u.button(gtx, id+":report", btnSecondary, label, true, func() { u.act.OpenURL(site.ReportURL) })
		})
	}
	if site.Action != "" {
		controls = append(controls, func(gtx C) D {
			return u.button(gtx, id+":action", btnSecondary, site.ActionLabel, true, func() { u.act.SiteAction(site.Key, site.Action) })
		})
	}
	if len(controls) > 0 {
		rows = append(rows, func(gtx C) D { return row(gtx, 8, controls...) })
	}
	if site.Hint != "" {
		rows = append(rows, func(gtx C) D { return u.text(gtx, 12.5, font.Normal, colDim, site.Hint) })
	}
	return column(gtx, 8, rows...)
}
