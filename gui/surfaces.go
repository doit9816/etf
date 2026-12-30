//go:build windows

package main

import (
	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

var (
	inputEdge   = walk.RGB(197, 211, 232)
	roundRegion = windows.NewLazySystemDLL("gdi32.dll").NewProc("CreateRoundRectRgn")
	setRegion   = windows.NewLazySystemDLL("user32.dll").NewProc("SetWindowRgn")
	edge        = walk.RGB(222, 230, 242)
)

// Windows owns the region after a successful SetWindowRgn.
func roundCorners(panel walk.Widget, diameter int, inset int) {
	s := panel.SizePixels()
	if s.Width <= 0 || s.Height <= 0 {
		return
	}
	d := uintptr(panel.AsWindowBase().IntFrom96DPI(diameter))
	r, _, _ := roundRegion.Call(uintptr(inset), uintptr(inset), uintptr(s.Width+1-inset), uintptr(s.Height+1-inset), d, d)
	if r != 0 {
		if ok, _, _ := setRegion.Call(uintptr(panel.Handle()), r, 1); ok == 0 {
			win.DeleteObject(win.HGDIOBJ(r))
		}
	}
}

func rounded(c Composite, diameter int, bg walk.Color) Composite {
	var panel *walk.Composite
	c.AssignTo = &panel
	c.Background = SolidColorBrush{Color: bg}
	c.OnSizeChanged = func() {
		if panel != nil {
			roundCorners(panel, diameter, 0)
		}
	}
	return c
}

func outline(body Composite, diameter int, bg, stroke walk.Color) Composite {
	inner := rounded(body, diameter-2, bg)
	return rounded(Composite{Layout: VBox{Margins: Margins{Left: 1, Right: 1, Top: 1, Bottom: 1}}, Children: []Widget{inner}}, diameter, stroke)
}
func card(items ...Widget) Composite {
	body := column(6, items...)
	body.Layout = VBox{Margins: Margins{Left: 15, Right: 15, Top: 7, Bottom: 7}, Spacing: 5}
	return outline(body, 22, paper, edge)
}

type borderless struct {
	Widget
	target func() walk.Widget
}

func (e borderless) Create(b *Builder) error {
	if err := e.Widget.Create(b); err != nil {
		return err
	}
	if edit, ok := e.target().(*walk.LineEdit); ok {
		panel := edit.Parent().(*walk.Composite).Parent()
		edit.FocusedChanged().Attach(func() {
			color := inputEdge
			if edit.Focused() {
				color = blue
			}
			if brush, err := walk.NewSolidColorBrush(color); err == nil {
				panel.SetBackground(brush)
			}
		})
	}
	h := e.target().Handle()
	win.SetWindowLong(h, win.GWL_EXSTYLE, win.GetWindowLong(h, win.GWL_EXSTYLE)&^win.WS_EX_CLIENTEDGE)
	win.SetWindowLong(h, win.GWL_STYLE, win.GetWindowLong(h, win.GWL_STYLE)&^win.WS_BORDER)
	win.SetWindowPos(h, 0, 0, 0, 0, 0, win.SWP_FRAMECHANGED|win.SWP_NOZORDER|win.SWP_NOMOVE|win.SWP_NOSIZE|win.SWP_NOACTIVATE)
	return nil
}

func inputFrame(e LineEdit) Composite {
	minW, maxW, stretch := e.MinSize.Width, e.MaxSize.Width, e.StretchFactor
	e.MinSize.Width, e.MaxSize.Width, e.StretchFactor = 0, 0, 0
	body := Composite{Layout: HBox{Margins: Margins{Left: 8, Right: 8}}, Children: []Widget{borderless{e, func() walk.Widget { return *e.AssignTo }}}}
	frame := outline(body, 14, paper, inputEdge)
	frame.MinSize = Size{Width: minW, Height: 32}
	frame.MaxSize = Size{Width: maxW, Height: 32}
	frame.StretchFactor = stretch
	return frame
}

// Keep the native selector and its keyboard and popup behavior.
func dropdownFrame(box ComboBox) ComboBox {
	previous := box.OnSizeChanged
	box.OnSizeChanged = func() {
		if previous != nil {
			previous()
		}
		if cb := *box.AssignTo; cb != nil {
			roundCorners(cb, 12, 1)
		}
	}
	return box
}
