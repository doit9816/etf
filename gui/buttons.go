//go:build windows

package main

import (
	"bytes"
	"image/png"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"github.com/lxn/win"

	"etf/core/desktop"
)

type actionButton struct {
	*walk.CustomWidget
	text              string
	selected, pressed bool
}

func (b *actionButton) SetText(s string) {
	b.text = s
	b.Accessibility().SetName(s)
	b.Invalidate()
}
func (b *actionButton) SetEnabled(on bool) {
	b.CustomWidget.SetEnabled(on)
	b.Invalidate()
}

func (g *workspaceView) bindActions() {
	for _, b := range g.actions {
		b.SetCursor(walk.CursorHand())
		b.FocusedChanged().Attach(func() { b.pressed = false; b.Invalidate() })
	}
}

func (g *workspaceView) releaseImages() {
	for _, im := range g.pictures {
		im.Dispose()
	}
}
func (g *workspaceView) draw(c *walk.Canvas, name string, r walk.Rectangle) error {
	if g.pictures == nil {
		g.pictures = map[string]*walk.Bitmap{}
	}
	if g.pictures[name] == nil {
		im, err := png.Decode(bytes.NewReader(desktop.Image(name)))
		if err != nil {
			return err
		}
		bm, err := walk.NewBitmapFromImage(im)
		if err != nil {
			return err
		}
		g.pictures[name] = bm
	}
	return c.DrawImageStretched(g.pictures[name], r)
}
func fill(c *walk.Canvas, r walk.Rectangle, color walk.Color, radius int) {
	b, err := walk.NewSolidColorBrush(color)
	if err != nil {
		return
	}
	defer b.Dispose()
	if radius == 0 {
		c.FillRectangle(b, r)
		return
	}
	c.FillRoundedRectangle(b, r, walk.Size{Width: radius, Height: radius})
}
func (g *workspaceView) artwork(name string, width, height int, bg walk.Color) Widget {
	var w *walk.CustomWidget
	size := Size{Width: width, Height: height}
	return CustomWidget{AssignTo: &w, MinSize: size, MaxSize: size, PaintMode: PaintNoErase, Paint: func(c *walk.Canvas, _ walk.Rectangle) error {
		r := w.ClientBounds()
		fill(c, r, bg, 0)
		return g.draw(c, name, r)
	}}
}

type buttonStyle int

const (
	normal buttonStyle = iota
	primary
	sendAction
	navigation
	quiet
)

func (g *workspaceView) button(dest **actionButton, label string, width int, style buttonStyle, icon string, click func()) Widget {
	b := &actionButton{text: label}
	if dest != nil {
		*dest = b
	}
	g.actions = append(g.actions, b)
	height := 34
	if style == navigation || style == sendAction {
		height = 42
	}
	size := Size{Width: width, Height: height}
	return CustomWidget{AssignTo: &b.CustomWidget, MinSize: size, MaxSize: size, Style: win.WS_TABSTOP,
		Accessibility: Accessibility{Name: label, Role: AccRolePushbutton},
		Font:          Font{Family: "Microsoft YaHei UI", PointSize: 10, Bold: style == primary || style == sendAction},
		PaintMode:     PaintNoErase, InvalidatesOnResize: true,
		Paint: func(c *walk.Canvas, _ walk.Rectangle) error {
			r := b.ClientBounds()
			bg, face, fg := paper, walk.RGB(237, 242, 251), ink
			name := icon
			switch style {
			case normal:
				if b.selected {
					face, fg = walk.RGB(222, 233, 255), blue
				}
			case sendAction:
				bg = dropTint
				fallthrough
			case primary:
				face = blue
				fg = paper
			case navigation, quiet:
				bg, face, fg = rail, rail, muted
				if b.selected {
					face = walk.RGB(222, 233, 255)
					fg = blue
					name += "_on"
				}
			}
			if !b.Enabled() {
				face, fg = rail, walk.RGB(154, 167, 187)
			} else if b.pressed {
				face, fg = walk.RGB(30, 72, 185), paper
			}
			fill(c, r, bg, 0)
			if b.Focused() && !b.selected {
				fill(c, r, walk.RGB(135, 174, 255), 16)
				r.X += 2
				r.Y += 2
				r.Width -= 4
				r.Height -= 4
			}
			fill(c, r, face, 14)
			flags := walk.TextSingleLine | walk.TextVCenter | walk.TextCenter
			if icon != "" {
				if err := g.draw(c, name, walk.Rectangle{X: 15, Y: (height - 20) / 2, Width: 20, Height: 20}); err != nil {
					return err
				}
				r.X = 48
				r.Width = width - 50
				flags = walk.TextSingleLine | walk.TextVCenter
			}
			return c.DrawText(b.text, b.Font(), fg, r, flags)
		},
		OnMouseDown: func(x, y int, key walk.MouseButton) {
			if key == walk.LeftButton {
				b.SetFocus()
				b.pressed = true
				b.Invalidate()
			}
		},
		OnMouseUp: func(x, y int, key walk.MouseButton) {
			if key != walk.LeftButton || !b.pressed {
				return
			}
			b.pressed = false
			b.Invalidate()
			r := b.ClientBoundsPixels()
			if x >= 0 && y >= 0 && x < r.Width && y < r.Height && b.Enabled() {
				click()
			}
		},
		OnKeyDown: func(k walk.Key) {
			if (k == walk.KeySpace || k == walk.KeyReturn) && !b.pressed {
				b.pressed = true
				b.Invalidate()
			}
		},
		OnKeyUp: func(k walk.Key) {
			if (k == walk.KeySpace || k == walk.KeyReturn) && b.pressed {
				b.pressed = false
				b.Invalidate()
				click()
			}
		},
	}
}
func (g *workspaceView) action(label string, width int, click func()) Widget {
	return g.button(nil, label, width, normal, "", click)
}
