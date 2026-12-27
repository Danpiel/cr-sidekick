package ui

import (
	"image"
	"image/color"
	"strconv"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/Danpiel/cr-sidekick/internal/i18n"
)

// setupStep is one of the things a new install needs before Sidekick works by itself.
type setupStep struct {
	key    string // the texts setup.<key> and setup.<key>.desc
	done   bool
	detail string        // replaces the description when set
	action layout.Widget // what gets the step done, nil when it waits for an earlier one
}

// setupSteps are the first steps in the order they are taken: the game's folder, the site, the addon, the logs.
func (u *UI) setupSteps(s State) []setupStep {
	L := s.Lang
	button := func(id, key string, enabled bool, do func()) layout.Widget {
		return func(gtx C) D { return u.button(gtx, "setup:"+id, btnPrimary, i18n.T(L, key), enabled, do) }
	}
	cancel := func(id string, do func()) layout.Widget {
		return func(gtx C) D { return u.button(gtx, "setup:"+id, btnSecondary, i18n.T(L, "common.cancel"), true, do) }
	}

	folder := setupStep{key: "folder", done: len(s.Folders) > 0}
	switch {
	case folder.done:
		folder.detail = s.Folders[0].Path
	case s.Searching:
		folder.detail = i18n.T(L, "setup.searching")
	default:
		folder.action = button("folder", "folders.add", true, u.act.AddFolder)
	}

	g := s.Guild
	site := setupStep{key: "site", done: g.Conn == GuildConnected}
	switch {
	case site.done:
		site.detail = i18n.T(L, "guild.signedIn", g.Name)
	case g.Conn == GuildPairing:
		site.detail = i18n.T(L, "guild.pairingText", g.Server)
		site.action = func(gtx C) D {
			return row(gtx, 8, func(gtx C) D { return u.code(gtx, g.Code) }, cancel("site:cancel", u.act.CancelGuild))
		}
	case g.Conn == GuildDisconnected:
		if g.Err != "" {
			site.detail = reasonText(L, g.Err)
		}
		site.action = button("site", "setup.site.do", true, u.act.ConnectGuild)
	default:
		site.detail = i18n.T(L, "guild.notOfficerText")
		if g.Conn == GuildError {
			site.detail = reasonText(L, g.Err)
		}
		site.action = button("site", "guild.retry", true, u.act.SyncGuild)
	}

	addon := setupStep{key: "addon"}
	var missing *Folder
	for i := range s.Folders {
		f := &s.Folders[i]
		switch {
		case !f.Forever:
		case f.Addon.Installed:
			addon.done = true
			addon.detail = i18n.T(L, "addon.installed", f.Addon.Version)
		case missing == nil:
			missing = f
		}
	}
	switch {
	case addon.done:
	case missing == nil:
		addon.detail = i18n.T(L, "setup.addon.noGame")
	case missing.Addon.Busy:
		addon.action = button("addon", "addon.installing", false, nil)
	default:
		if missing.Addon.Err != "" {
			addon.detail = i18n.Sentence(L, missing.Addon.Err)
		}
		path := missing.Path
		addon.action = button("addon", "addon.install", g.AddonLatest != "", func() { u.act.InstallAddon(path) })
	}

	ch := s.Chronicle
	logs := setupStep{key: "logs", done: ch.Connected && (s.AutoUpload || s.UploadDeclined)}
	switch {
	case logs.done && s.AutoUpload:
		logs.detail = i18n.T(L, "setup.logs.done", ch.Site)
	case logs.done:
		logs.detail = i18n.T(L, "site.manual")
	case ch.Connected:
		logs.detail = i18n.T(L, "setup.logs.signedIn", ch.Site)
		logs.action = button("logs:on", "setup.logs.on", true, func() { u.act.SetAutoUpload(true) })
	case ch.Pairing:
		logs.detail = i18n.T(L, "chronicle.pairing")
		logs.action = func(gtx C) D {
			ws := []layout.Widget{cancel("logs:cancel", u.act.CancelChronicle)}
			if ch.Code != "" {
				ws = append([]layout.Widget{func(gtx C) D { return u.code(gtx, ch.Code) }}, ws...)
			}
			return row(gtx, 8, ws...)
		}
	default:
		if ch.Message != "" {
			logs.detail = i18n.Sentence(L, ch.Message)
		}
		logs.action = button("logs", "setup.logs.do", true, u.act.ConnectChronicle)
	}
	return []setupStep{folder, site, addon, logs}
}

// needsSetup tells whether the first steps are shown: until each is done, or the user puts them away.
func needsSetup(steps []setupStep, hidden bool) bool {
	if hidden {
		return false
	}
	for _, st := range steps {
		if !st.done {
			return true
		}
	}
	return false
}

func (u *UI) setupCard(gtx C, s State, steps []setupStep) D {
	L := s.Lang
	done := 0
	for _, st := range steps {
		if st.done {
			done++
		}
	}
	right := func(gtx C) D {
		return row(gtx, 12,
			func(gtx C) D { return u.chip(gtx, i18n.T(L, "setup.progress", done, len(steps)), colGold) },
			func(gtx C) D { return u.link(gtx, "setup:hide", i18n.T(L, "setup.hide"), u.act.HideSetup) },
		)
	}
	return u.accentCard(gtx, colGold, func(gtx C) D {
		body := []layout.Widget{
			func(gtx C) D { return u.cardTitle(gtx, i18n.T(L, "setup.title"), right) },
			func(gtx C) D { return u.para(gtx, i18n.T(L, "setup.text")) },
		}
		for i, st := range steps {
			i, st := i, st
			body = append(body, hline, func(gtx C) D { return u.setupRow(gtx, L, i+1, st) })
		}
		return column(gtx, 12, body...)
	})
}

func (u *UI) setupRow(gtx C, L string, n int, st setupStep) D {
	children := []layout.FlexChild{
		layout.Rigid(func(gtx C) D { return u.stepMark(gtx, n, st.done) }),
		hspace(14),
		layout.Flexed(1, func(gtx C) D {
			col := colText
			if st.done {
				col = colMuted
			}
			detail := st.detail
			if detail == "" {
				detail = i18n.T(L, "setup."+st.key+".desc")
			}
			return column(gtx, 2,
				func(gtx C) D { return u.text(gtx, 14, font.SemiBold, col, i18n.T(L, "setup."+st.key)) },
				func(gtx C) D { return u.text(gtx, 12.5, font.Normal, colDim, detail) },
			)
		}),
	}
	if st.action != nil && !st.done {
		children = append(children, hspace(16), layout.Rigid(st.action))
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
}

// stepMark is a step's number in a ring, or a green tick once it is done.
func (u *UI) stepMark(gtx C, n int, done bool) D {
	sz := gtx.Dp(26)
	size := image.Pt(sz, sz)
	gtx.Constraints = layout.Exact(size)
	if done {
		fill(gtx, size, sz/2, alpha(colGood, 0x24))
		w := float32(sz)
		var p clip.Path
		p.Begin(gtx.Ops)
		p.MoveTo(f32.Pt(w*0.31, w*0.52))
		p.LineTo(f32.Pt(w*0.45, w*0.66))
		p.LineTo(f32.Pt(w*0.70, w*0.37))
		paint.FillShape(gtx.Ops, colGood, clip.Stroke{Path: p.End(), Width: float32(gtx.Dp(2))}.Op())
		return D{Size: size}
	}
	stroke(gtx, size, sz/2, float32(gtx.Dp(1)), colGold)
	return layout.Center.Layout(gtx, func(gtx C) D { return u.text(gtx, 12.5, font.Bold, colGold, strconv.Itoa(n)) })
}

// flowIcon is a rounded tile with the way a feature's data moves: up to the site, down into the game, or both;
// gold when the feature is on.
func flowIcon(gtx C, dir string, on bool) D {
	sz := gtx.Dp(36)
	bg, fg := colChip, colDim
	if on {
		bg, fg = colGoldSoft, colGold
	}
	fill(gtx, image.Pt(sz, sz), gtx.Dp(9), bg)
	mid := float32(sz) / 2
	switch dir {
	case "dir.toSite":
		vArrow(gtx, mid, sz, true, fg)
	case "dir.toGame":
		vArrow(gtx, mid, sz, false, fg)
	default:
		off := float32(gtx.Dp(5))
		vArrow(gtx, mid-off, sz, true, fg)
		vArrow(gtx, mid+off, sz, false, fg)
	}
	return D{Size: image.Pt(sz, sz)}
}

// vArrow draws an arrow at x in a tile sz pixels high.
func vArrow(gtx C, x float32, sz int, up bool, col color.NRGBA) {
	top, bottom := float32(gtx.Dp(11)), float32(sz-gtx.Dp(11))
	tip, head := bottom, bottom-float32(gtx.Dp(4))
	if up {
		tip, head = top, top+float32(gtx.Dp(4))
	}
	a := float32(gtx.Dp(4))
	var p clip.Path
	p.Begin(gtx.Ops)
	p.MoveTo(f32.Pt(x, top))
	p.LineTo(f32.Pt(x, bottom))
	p.MoveTo(f32.Pt(x-a, head))
	p.LineTo(f32.Pt(x, tip))
	p.LineTo(f32.Pt(x+a, head))
	paint.FillShape(gtx.Ops, col, clip.Stroke{Path: p.End(), Width: float32(gtx.Dp(1.8))}.Op())
}
