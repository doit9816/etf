package main

import (
	"etf/core/notes"
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"image/color"
)

func (g *fyneGUI) buildNotes() fyne.CanvasObject {
	b := &g.notes
	book, err := notes.Open()
	if err != nil {
		return widget.NewLabel("便签读取失败：" + err.Error())
	}
	b.Book = book
	search := widget.NewEntry()
	search.SetPlaceHolder("搜索便签全文")
	pending := widget.NewCheck("仅待办", nil)
	archive := widget.NewCheck("已归档", nil)
	hint := widget.NewLabel("")
	var rows []notes.Note
	list := widget.NewList(func() int { return len(rows) }, func() fyne.CanvasObject {
		l := widget.NewLabel("")
		l.Truncation = fyne.TextTruncateEllipsis
		return l
	}, func(i widget.ListItemID, o fyne.CanvasObject) {
		if i < len(rows) {
			o.(*widget.Label).SetText(rows[i].Summary())
		}
	})
	p := &notes.Pane{Board: b, Dispatch: fyne.Do, Pop: func(n notes.Note) { g.editNote(n) }}
	b.Pane = p
	b.Refresh = p.Refresh
	b.New = func() { g.editNote(notes.Note{}) }
	title := widget.NewEntry()
	title.SetPlaceHolder("标题（可选）")
	body := widget.NewMultiLineEntry()
	body.Wrapping = fyne.TextWrapWord
	body.SetPlaceHolder("在这里直接写便签…")
	pin := widget.NewCheck("置顶", nil)
	todo := widget.NewCheck("待办", nil)
	done := widget.NewCheck("完成", nil)
	shade := widget.NewSelect(notes.Colors, nil)
	tint := canvas.NewRectangle(color.Transparent)
	tint.CornerRadius = 10
	move := widget.NewButton("归档", p.Archive)
	info := widget.NewLabel("")
	p.Focus = func() { g.w.Canvas().Focus(body) }
	p.Status = func(s string) { hint.SetText(s); info.SetText(p.Active.Note.Info()) }
	p.List = func(idx int) {
		rows = p.Rows
		list.Refresh()
		if idx < 0 {
			list.UnselectAll()
		} else {
			list.Select(idx)
		}
	}
	list.OnSelected = p.Select
	change := func() {
		if p.Busy || p.Active == nil {
			return
		}
		p.Change(notes.Note{Title: title.Text, Text: body.Text, Pinned: pin.Checked, Todo: todo.Checked, Done: done.Checked, Color: shade.SelectedIndex()})
	}
	title.OnChanged = func(string) { change() }
	body.OnChanged = title.OnChanged
	pin.OnChanged = func(bool) { change() }
	done.OnChanged = pin.OnChanged
	todo.OnChanged = func(on bool) {
		if on {
			done.Enable()
		} else {
			done.SetChecked(false)
			done.Disable()
		}
		change()
	}
	shade.OnChanged = func(string) {
		colors := []color.NRGBA{{}, {77, 199, 115, 72}, {246, 201, 60, 80}, {57, 139, 245, 64}, {241, 115, 161, 70}}
		if i := shade.SelectedIndex(); i >= 0 {
			tint.FillColor = colors[i]
			tint.Refresh()
			change()
		}
	}
	p.Show = func(n notes.Note) {
		title.SetText(n.Title)
		body.SetText(n.Text)
		pin.SetChecked(n.Pinned)
		todo.SetChecked(n.Todo)
		done.SetChecked(n.Done)
		if !n.Todo {
			done.Disable()
		}
		shade.SetSelectedIndex(n.Shade())
		if n.Archived {
			move.SetText("恢复")
		} else {
			move.SetText("归档")
		}
	}
	filter := func() { p.Query = search.Text; p.Pending = pending.Checked; p.Archived = archive.Checked; p.Refresh() }
	search.OnChanged = func(string) { filter() }
	pending.OnChanged = func(bool) { filter() }
	archive.OnChanged = pending.OnChanged
	add := widget.NewButton("＋ 新建便签", p.New)
	add.Importance = widget.HighImportance
	spacer := canvas.NewRectangle(color.Transparent)
	spacer.SetMinSize(fyne.NewSize(186, 1))
	left := container.NewBorder(container.NewVBox(spacer, container.NewHBox(pending, archive)), nil, nil, nil, pageCard(list))
	right := container.NewBorder(container.NewVBox(title, container.NewBorder(nil, nil, info, shade)), container.NewVBox(container.NewBorder(nil, nil, container.NewHBox(pin, todo, done), move), container.NewBorder(nil, nil, nil, container.NewHBox(widget.NewButton("独立窗口", p.Detach), widget.NewButton("保存", func() { p.Active.Save() })), hint)), nil, nil, container.NewStack(tint, inset(7, 7, body)))
	p.Refresh()
	return container.NewBorder(container.NewBorder(nil, nil, nil, add, search), nil, left, nil, pageCard(right))
}

func (g *fyneGUI) editNote(n notes.Note) (fyne.Window, *widget.Entry) {
	e := g.notes.Edit(n)
	if e == nil {
		return nil, nil
	}
	w := fyne.CurrentApp().NewWindow("ETF · 便签")
	e.Dispatch = fyne.Do
	e.Focus = func() { w.Show(); w.RequestFocus() }
	status := widget.NewLabel("仅保存在本机")
	status.Wrapping = fyne.TextWrapWord
	e.Status = status.SetText
	text := widget.NewMultiLineEntry()
	text.Wrapping = fyne.TextWrapWord
	text.SetPlaceHolder("写下想法，首行会显示在列表中…")
	text.SetText(n.Text)
	text.OnChanged = func(s string) { e.Note.Text = s; e.Changed() }
	check := func(label string, p *bool) *widget.Check {
		c := widget.NewCheck(label, nil)
		c.SetChecked(*p)
		c.OnChanged = func(on bool) { *p = on; e.Changed() }
		return c
	}
	pin := check("列表置顶", &e.Note.Pinned)
	todo := check("待办", &e.Note.Todo)
	done := check("已完成", &e.Note.Done)
	if !n.Todo {
		done.Disable()
	}
	todo.OnChanged = func(on bool) {
		e.Note.Todo = on
		if on {
			done.Enable()
		} else {
			done.SetChecked(false)
			done.Disable()
		}
		e.Changed()
	}
	closeNote := func() {
		if e.Close() {
			w.SetCloseIntercept(nil)
			w.Close()
		} else {
			dialog.ShowConfirm("便签未保存", "无法保存这次修改，是否放弃未保存的内容并关闭？", func(discard bool) {
				if discard {
					e.Discard()
					w.SetCloseIntercept(nil)
					w.Close()
				}
			}, w)
		}
	}
	w.SetCloseIntercept(closeNote)
	w.SetOnClosed(e.Discard)
	label := "归档"
	if n.Archived {
		label = "恢复"
	}
	archive := widget.NewButton(label, func() { e.Note.Archived = !n.Archived; closeNote(); e.Note.Archived = n.Archived })
	save := widget.NewButton("保存", func() { e.Save() })
	save.Importance = widget.HighImportance
	w.SetContent(inset(8, 10, container.NewBorder(container.NewHBox(pin, todo, done), container.NewBorder(nil, nil, nil, container.NewHBox(archive, save), status), nil, nil, text)))
	w.Resize(fyne.NewSize(420, 320))
	w.Show()
	w.Canvas().Focus(text)
	return w, text
}
