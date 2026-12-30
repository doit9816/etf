package main

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"etf/core/desktop"
)

type workspaceTheme struct {
	fyne.Theme
	variant fyne.ThemeVariant
}

func (g *fyneGUI) applyAppearance(dark bool) {
	g.darkMode.Store(dark)
	variant := theme.VariantLight
	if dark {
		variant = theme.VariantDark
	}
	fyne.CurrentApp().Settings().SetTheme(workspaceTheme{theme.DefaultTheme(), variant})
	for i, b := range g.nav {
		g.refreshNavIcon(i, b)
	}
}

func (g *fyneGUI) refreshNavIcon(i int, b *widget.Button) {
	icon := desktop.Pages[i].Icon
	if b.Importance == widget.HighImportance || g.darkMode.Load() {
		icon += "_dark"
	}
	b.SetIcon(art(icon))
	b.Refresh()
}

func (t workspaceTheme) Size(n fyne.ThemeSizeName) float32 {
	switch n {
	case theme.SizeNameInputRadius, theme.SizeNameSelectionRadius:
		return 8
	case theme.SizeNameInputBorder:
		return 1
	case theme.SizeNamePadding:
		return 6
	}
	return t.Theme.Size(n)
}
func (t workspaceTheme) Color(n fyne.ThemeColorName, _ fyne.ThemeVariant) color.Color {
	v := t.variant
	if n == theme.ColorNamePrimary {
		return color.NRGBA{41, 95, 229, 255}
	}
	if v == theme.VariantLight {
		switch n {
		case theme.ColorNameBackground:
			return color.White
		case theme.ColorNameButton:
			return color.NRGBA{237, 242, 251, 255}
		case theme.ColorNameInputBackground:
			return color.NRGBA{249, 251, 254, 255}
		case theme.ColorNameInputBorder, theme.ColorNameSeparator:
			return color.NRGBA{218, 227, 240, 255}
		case theme.ColorNameForeground:
			return color.NRGBA{23, 39, 66, 255}
		}
	}
	return t.Theme.Color(n, v)
}
func art(name string) fyne.Resource { return fyne.NewStaticResource(name+".png", desktop.Image(name)) }
func illustration(name string, w, h float32) fyne.CanvasObject {
	im := canvas.NewImageFromResource(art(name))
	im.FillMode = canvas.ImageFillContain
	im.SetMinSize(fyne.NewSize(w, h))
	return im
}
func label(text string) *widget.Label {
	return widget.NewLabelWithStyle(text, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
}
func section(text string, items ...fyne.CanvasObject) fyne.CanvasObject {
	heading := label(text)
	heading.SizeName = theme.SizeNameSubHeadingText
	return inset(3, 6, pageCard(container.NewVBox(heading, container.NewVBox(items...))))
}

func pageCard(content fyne.CanvasObject) fyne.CanvasObject {
	panel := canvas.NewRectangle(color.NRGBA{104, 145, 202, 8})
	panel.CornerRadius = 12
	panel.StrokeWidth = 1
	panel.StrokeColor = color.NRGBA{116, 148, 192, 72}
	return container.NewStack(panel, inset(8, 12, content))
}

func inset(y, x float32, obj fyne.CanvasObject) fyne.CanvasObject {
	return container.New(layout.NewCustomPaddedLayout(y, y, x, x), obj)
}
