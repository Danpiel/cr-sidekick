package ui

import (
	"image"
	"image/color"
	"time"

	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

type (
	C = layout.Context
	D = layout.Dimensions
)

type btnKind int

const (
	btnPrimary btnKind = iota
	btnSecondary
	btnGhost
	btnDanger
)

// pendingBool is a switch's new value while the app applies it, so the switch moves at once.
type pendingBool struct {
	val   bool
	until time.Time
}

const pendingFor = 3 * time.Second

func (u *UI) clickable(id string) *widget.Clickable {
	c, ok := u.clicks[id]
	if !ok {
		c = new(widget.Clickable)
		u.clicks[id] = c
	}
	return c
}

// run calls an action on its own goroutine: actions may open dialogs or wait on the network.
func (u *UI) run(do func()) {
	if do != nil {
		go do()
	}
}

// label is a text in the window's face.
func (u *UI) label(size float32, weight font.Weight, col color.NRGBA, s string) material.LabelStyle {
	l := material.Label(u.th, unit.Sp(size), s)
	l.Font = font.Font{Typeface: faceSans, Weight: weight}
	l.Color = col
	return l
}

func (u *UI) text(gtx C, size float32, weight font.Weight, col color.NRGBA, s string) D {
	gtx.Constraints.Min.Y = 0
	return u.label(size, weight, col, s).Layout(gtx)
}

// line is a text cut to one line with an ellipsis.
func (u *UI) line(gtx C, size float32, weight font.Weight, col color.NRGBA, s string) D {
	gtx.Constraints.Min.Y = 0
	l := u.label(size, weight, col, s)
	l.MaxLines = 1
	l.Truncator = "…"
	return l.Layout(gtx)
}

func (u *UI) mono(gtx C, size float32, col color.NRGBA, s string) D {
	gtx.Constraints.Min.Y = 0
	l := material.Label(u.th, unit.Sp(size), s)
	l.Font = font.Font{Typeface: faceMono, Weight: font.Bold}
	l.Color = col
	return l.Layout(gtx)
}

// para is a muted paragraph that wraps.
func (u *UI) para(gtx C, s string) D {
	return u.text(gtx, 13, font.Normal, colMuted, s)
}

func fill(gtx C, size image.Point, radius int, c color.NRGBA) {
	defer clip.UniformRRect(image.Rectangle{Max: size}, radius).Push(gtx.Ops).Pop()
	paint.Fill(gtx.Ops, c)
}

func stroke(gtx C, size image.Point, radius int, width float32, c color.NRGBA) {
	rr := clip.UniformRRect(image.Rectangle{Max: size}, radius)
	paint.FillShape(gtx.Ops, c, clip.Stroke{Path: rr.Path(gtx.Ops), Width: width}.Op())
}

// button draws a flat button as wide as its label; do runs on its own goroutine when it is clicked.
func (u *UI) button(gtx C, id string, kind btnKind, label string, enabled bool, do func()) D {
	gtx.Constraints.Min = image.Point{}
	return u.buttonLayout(gtx, id, kind, label, enabled, do)
}

// wideButton is a button as wide as the space it is given.
func (u *UI) wideButton(gtx C, id string, kind btnKind, label string, enabled bool, do func()) D {
	gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
	return u.buttonLayout(gtx, id, kind, label, enabled, do)
}

func (u *UI) buttonLayout(gtx C, id string, kind btnKind, label string, enabled bool, do func()) D {
	c := u.clickable(id)
	for c.Clicked(gtx) {
		if enabled {
			u.run(do)
		}
	}
	return c.Layout(gtx, func(gtx C) D {
		var bg, fg, border color.NRGBA
		hover := enabled && c.Hovered()
		switch kind {
		case btnPrimary:
			bg, fg = colGold, colGoldInk
			if hover {
				bg = colGold2
			}
		case btnSecondary:
			bg, fg, border = colPanel2, colText, colLine2
			if hover {
				bg, border = colHover, colGold
			}
		case btnGhost:
			fg = colGold
			if hover {
				bg = colGoldSoft
			}
		case btnDanger:
			fg, border = colBad, alpha(colBad, 0x66)
			if hover {
				bg = alpha(colBad, 0x1a)
			}
		}
		if !enabled {
			bg, fg, border = alpha(bg, bg.A/3), alpha(fg, 0x66), alpha(border, border.A/2)
		}
		l := u.label(13, font.SemiBold, fg, label)
		l.MaxLines = 1
		return layout.Stack{Alignment: layout.Center}.Layout(gtx,
			layout.Expanded(func(gtx C) D {
				sz := gtx.Constraints.Min
				r := gtx.Dp(7)
				if bg.A > 0 {
					fill(gtx, sz, r, bg)
				}
				if border.A > 0 {
					stroke(gtx, sz, r, float32(gtx.Dp(1)), border)
				}
				if enabled {
					defer clip.Rect{Max: sz}.Push(gtx.Ops).Pop()
					pointer.CursorPointer.Add(gtx.Ops)
				}
				return D{Size: sz}
			}),
			layout.Stacked(func(gtx C) D {
				return layout.Inset{Top: 7, Bottom: 7, Left: 14, Right: 14}.Layout(gtx, l.Layout)
			}),
		)
	})
}

// link is a small gold text that runs do when clicked.
func (u *UI) link(gtx C, id, label string, do func()) D {
	c := u.clickable(id)
	for c.Clicked(gtx) {
		u.run(do)
	}
	return c.Layout(gtx, func(gtx C) D {
		col := colGold
		if c.Hovered() {
			col = colGold2
		}
		dims := u.text(gtx, 13, font.SemiBold, col, label)
		defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
		pointer.CursorPointer.Add(gtx.Ops)
		return dims
	})
}

// toggle is an on/off switch; set runs with the new value, which the switch shows until the app's state agrees.
func (u *UI) toggle(gtx C, id string, on, enabled bool, set func(bool)) D {
	if p, ok := u.pending[id]; ok {
		if p.val == on || gtx.Now.After(p.until) {
			delete(u.pending, id)
		} else {
			on = p.val
		}
	}
	c := u.clickable(id)
	for c.Clicked(gtx) {
		if enabled && set != nil {
			on = !on
			u.pending[id] = pendingBool{val: on, until: gtx.Now.Add(pendingFor)}
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(pendingFor)})
			v := on
			go set(v)
		}
	}
	return c.Layout(gtx, func(gtx C) D {
		w, h := gtx.Dp(40), gtx.Dp(22)
		track, knob := colLine2, colMuted
		if on {
			track, knob = colGold, colGoldInk
		}
		if c.Hovered() && enabled {
			if on {
				track = colGold2
			} else {
				knob = colText
			}
		}
		if !enabled {
			track, knob = alpha(track, 0x55), alpha(knob, 0x88)
		}
		fill(gtx, image.Pt(w, h), h/2, track)
		k := h - gtx.Dp(6)
		x := gtx.Dp(3)
		if on {
			x = w - k - gtx.Dp(3)
		}
		off := op.Offset(image.Pt(x, gtx.Dp(3))).Push(gtx.Ops)
		fill(gtx, image.Pt(k, k), k/2, knob)
		off.Pop()
		if enabled {
			defer clip.Rect{Max: image.Pt(w, h)}.Push(gtx.Ops).Pop()
			pointer.CursorPointer.Add(gtx.Ops)
		}
		return D{Size: image.Pt(w, h)}
	})
}

// chip is a small pill with a tinted background.
func (u *UI) chip(gtx C, label string, col color.NRGBA) D {
	gtx.Constraints.Min = image.Point{}
	l := u.label(11.5, font.SemiBold, col, label)
	l.MaxLines = 1
	return layout.Stack{}.Layout(gtx,
		layout.Expanded(func(gtx C) D {
			sz := gtx.Constraints.Min
			fill(gtx, sz, sz.Y/2, alpha(col, 0x24))
			return D{Size: sz}
		}),
		layout.Stacked(func(gtx C) D {
			return layout.Inset{Top: 2, Bottom: 3, Left: 9, Right: 9}.Layout(gtx, l.Layout)
		}),
	)
}

// dot is a status light with a soft halo.
func dot(gtx C, col color.NRGBA, size unit.Dp) D {
	s := gtx.Dp(size)
	halo := s + gtx.Dp(6)
	fill(gtx, image.Pt(halo, halo), halo/2, alpha(col, 0x30))
	off := op.Offset(image.Pt((halo-s)/2, (halo-s)/2)).Push(gtx.Ops)
	fill(gtx, image.Pt(s, s), s/2, col)
	off.Pop()
	return D{Size: image.Pt(halo, halo)}
}

// card is a rounded panel with a hairline border, as wide as it may be.
func (u *UI) card(gtx C, w layout.Widget) D {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	return layout.Stack{}.Layout(gtx,
		layout.Expanded(func(gtx C) D {
			sz := gtx.Constraints.Min
			r := gtx.Dp(12)
			fill(gtx, sz, r, colPanel)
			stroke(gtx, sz, r, float32(gtx.Dp(1)), colLine)
			return D{Size: sz}
		}),
		layout.Stacked(func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return layout.UniformInset(18).Layout(gtx, w)
		}),
	)
}

// cardTitle is a card's heading with an optional widget on its right.
func (u *UI) cardTitle(gtx C, title string, right layout.Widget) D {
	children := []layout.FlexChild{
		layout.Flexed(1, func(gtx C) D { return u.text(gtx, 15, font.SemiBold, colText, title) }),
	}
	if right != nil {
		children = append(children, layout.Rigid(right))
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
}

func hline(gtx C) D {
	h := gtx.Dp(1)
	sz := image.Pt(gtx.Constraints.Max.X, h)
	fill(gtx, sz, 0, colLine)
	return D{Size: sz}
}

func vspace(dp unit.Dp) layout.FlexChild {
	return layout.Rigid(layout.Spacer{Height: dp}.Layout)
}

func hspace(dp unit.Dp) layout.FlexChild {
	return layout.Rigid(layout.Spacer{Width: dp}.Layout)
}

// column stacks widgets top to bottom with gap between them. A widget that draws nothing takes no gap either.
func column(gtx C, gapDp unit.Dp, ws ...layout.Widget) D {
	gap := gtx.Dp(gapDp)
	size := image.Pt(gtx.Constraints.Min.X, 0)
	maxY := gtx.Constraints.Max.Y
	for _, w := range ws {
		if w == nil {
			continue
		}
		c := gtx
		c.Constraints.Min.Y = 0
		c.Constraints.Max.Y = max(maxY-size.Y, 0)
		m := op.Record(gtx.Ops)
		d := w(c)
		call := m.Stop()
		if d.Size.Y == 0 {
			continue
		}
		if size.Y > 0 {
			size.Y += gap
		}
		off := op.Offset(image.Pt(0, size.Y)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		off.Pop()
		size.Y += d.Size.Y
		size.X = max(size.X, d.Size.X)
	}
	size.Y = max(size.Y, gtx.Constraints.Min.Y)
	return D{Size: size}
}

// row lays widgets left to right, centred vertically, with gap between them.
func row(gtx C, gap unit.Dp, ws ...layout.Widget) D {
	children := make([]layout.FlexChild, 0, 2*len(ws))
	for _, w := range ws {
		if w == nil {
			continue
		}
		if len(children) > 0 {
			children = append(children, hspace(gap))
		}
		children = append(children, layout.Rigid(w))
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
}

// segmented is a row of choices with one selected; pick runs with the chosen value.
func (u *UI) segmented(gtx C, id string, options []Option, selected string, pick func(string)) D {
	gtx.Constraints.Min = image.Point{}
	return layout.Stack{}.Layout(gtx,
		layout.Expanded(func(gtx C) D {
			sz := gtx.Constraints.Min
			r := gtx.Dp(9)
			fill(gtx, sz, r, colChip)
			stroke(gtx, sz, r, float32(gtx.Dp(1)), colLine)
			return D{Size: sz}
		}),
		layout.Stacked(func(gtx C) D {
			children := make([]layout.FlexChild, 0, len(options))
			for _, o := range options {
				o := o
				children = append(children, layout.Rigid(func(gtx C) D {
					c := u.clickable(id + ":" + o.Value)
					for c.Clicked(gtx) {
						if o.Value != selected {
							u.run(func() { pick(o.Value) })
						}
					}
					return layout.UniformInset(2).Layout(gtx, func(gtx C) D {
						return c.Layout(gtx, func(gtx C) D {
							on := o.Value == selected
							fg := colMuted
							if on {
								fg = colGoldInk
							} else if c.Hovered() {
								fg = colText
							}
							l := u.label(12.5, font.SemiBold, fg, o.Label)
							l.MaxLines = 1
							return layout.Stack{}.Layout(gtx,
								layout.Expanded(func(gtx C) D {
									sz := gtx.Constraints.Min
									if on {
										fill(gtx, sz, gtx.Dp(7), colGold)
									}
									defer clip.Rect{Max: sz}.Push(gtx.Ops).Pop()
									pointer.CursorPointer.Add(gtx.Ops)
									return D{Size: sz}
								}),
								layout.Stacked(func(gtx C) D {
									return layout.Inset{Top: 5, Bottom: 5, Left: 12, Right: 12}.Layout(gtx, l.Layout)
								}),
							)
						})
					})
				}))
			}
			return layout.Flex{}.Layout(gtx, children...)
		}),
	)
}

// settingRow is a title and description on the left and a control on the right.
func (u *UI) settingRow(gtx C, title, desc string, status layout.Widget, control layout.Widget) D {
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx C) D {
			return column(gtx, 3,
				func(gtx C) D { return u.text(gtx, 14, font.SemiBold, colText, title) },
				func(gtx C) D {
					if desc == "" {
						return D{}
					}
					return u.para(gtx, desc)
				},
				status,
			)
		}),
		hspace(16),
		layout.Rigid(control),
	)
}

// alignEnd makes a widget sit at the right edge of the space it is given.
func alignEnd(w layout.Widget) layout.Widget {
	return func(gtx C) D {
		return layout.E.Layout(gtx, w)
	}
}
