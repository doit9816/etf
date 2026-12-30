//go:build windows

package main

import (
	"etf/core/notes"
	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"github.com/lxn/win"
	"strings"
)

func (g *etfGUI) buildNotes() Composite {
	b := &g.notes
	book, err := notes.Open()
	if err != nil {
		return column(8, hint("便签读取失败："+err.Error()), VSpacer{})
	}
	b.Book = book
	var search *walk.LineEdit
	var filters [3]*actionButton
	var list *walk.ListBox
	var status *walk.Label
	var title *walk.LineEdit
	var body *walk.TextEdit
	var task, more *actionButton
	var info *walk.Label

	p := &notes.Pane{Board: b, Dispatch: g.uiSync, Pop: func(n notes.Note) { g.editNote(n) }}
	b.Pane = p
	b.Refresh = p.Refresh
	b.New = func() { g.editNote(notes.Note{}) }
	p.Focus = func() { body.SetFocus() }
	p.Status = func(s string) { status.SetText(s); status.SetToolTipText(s); info.SetText(p.Active.Note.Info()) }
	p.List = func(idx int) {
		labels := make([]string, len(p.Rows))
		for i, n := range p.Rows {
			labels[i] = n.Summary()
		}
		list.SetModel(labels)
		list.SetCurrentIndex(idx)
	}
	paint := func(i int) {
		c := []walk.Color{paper, walk.RGB(230, 249, 224), walk.RGB(255, 247, 207), walk.RGB(226, 241, 255), walk.RGB(255, 232, 239)}
		if brush, err := walk.NewSolidColorBrush(c[i]); err == nil {
			body.SetBackground(brush)
		}
	}
	p.Show = func(n notes.Note) {
		title.SetText(n.Title)
		body.SetText(strings.ReplaceAll(n.Text, "\n", "\r\n"))

		paint(n.Shade())
	}
	syncTask := func(n notes.Note) {
		label := "设为待办"
		if n.Todo {
			label = "标为完成"
			if n.Done {
				label = "重新打开"
			}
		}
		task.SetText(label)
	}
	show := p.Show
	p.Show = func(n notes.Note) { show(n); syncTask(n) }
	change := func() {
		if p.Busy || p.Active == nil {
			return
		}
		n := p.Active.Note
		n.Title = title.Text()
		n.Text = body.Text()
		p.Change(n)
	}
	toggle := func() {
		n := p.Active.Note
		if n.Todo {
			n.Done = !n.Done
		} else {
			n.Todo = true
		}
		syncTask(n)
		p.Change(n)
	}
	filter := func(i int) {
		p.Pending = i == 1
		p.Archived = i == 2
		for j, b := range filters {
			b.selected = i == j
			b.Invalidate()
		}
		p.Refresh()
	}
	tabs := []Widget{}
	for i, name := range []string{"全部", "待办", "归档"} {
		tabs = append(tabs, g.button(&filters[i], name, 56, normal, "", func() { filter(i) }))
	}
	filters[0].selected = true
	entries := card(borderless{ListBox{AssignTo: &list, OnCurrentIndexChanged: func() { p.Select(list.CurrentIndex()) }}, func() walk.Widget { return list }})
	entries.StretchFactor = 100
	left := column(9, row(LineEdit{AssignTo: &search, CueBanner: "搜索便签", OnTextChanged: func() {
		if p.Active != nil {
			p.Query = search.Text()
			p.Refresh()
		}
	}}), row(tabs...),
		entries,
		row(g.button(nil, "＋ 新建便签", 188, primary, "", func() { p.New(); search.SetText(""); filter(0) })))
	left.MinSize = Size{Width: 188}
	left.MaxSize = left.MinSize
	right := card(row(borderless{LineEdit{AssignTo: &title, Font: Font{Family: "Microsoft YaHei UI", PointSize: 14, Bold: true}, CueBanner: "添加标题", OnTextChanged: change}, func() walk.Widget { return title }}),
		Label{AssignTo: &info, TextColor: muted, EllipsisMode: EllipsisEnd},
		borderless{TextEdit{AssignTo: &body, VScroll: true, OnTextChanged: change}, func() walk.Widget { return body }},
		row(Label{AssignTo: &status, TextColor: muted, MaxSize: Size{Width: 140}, EllipsisMode: EllipsisEnd}, HSpacer{}, g.button(&task, "设为待办", 84, normal, "", toggle), g.button(&more, "更多 ▾", 70, normal, "", func() { g.noteMenu(more, p, paint, syncTask) })))
	right.StretchFactor = 100
	return column(8, Composite{StretchFactor: 100, Layout: HBox{MarginsZero: true, Spacing: 14}, Children: []Widget{left, right}})
}

func (g *etfGUI) noteMenu(btn *actionButton, p *notes.Pane, paint func(int), syncTask func(notes.Note)) {
	h := win.CreatePopupMenu()
	if h == 0 {
		return
	}
	defer win.DestroyMenu(h)
	n := p.Active.Note
	add := func(id uintptr, label string) { hfAppendMenuW(h, hfMF_STRING, id, utf16Str(label)) }
	add(1, "独立窗口")
	add(2, "立即保存")
	if n.Pinned {
		add(3, "取消置顶")
	} else {
		add(3, "列表置顶")
	}
	if n.Todo {
		add(4, "转为普通便签")
	}
	if n.Archived {
		add(5, "恢复便签")
	} else {
		add(5, "归档便签")
	}
	hfAppendMenuW(h, 0x800, 0, nil)
	for i, label := range notes.Colors {
		var flags uint32
		if i == n.Shade() {
			flags = 8
		}
		hfAppendMenuW(h, flags, uintptr(10+i), utf16Str("底色 · "+label))
	}
	var r win.RECT
	win.GetWindowRect(btn.Handle(), &r)
	cmd := int(win.TrackPopupMenu(h, win.TPM_RETURNCMD|win.TPM_RIGHTBUTTON|win.TPM_RIGHTALIGN|win.TPM_BOTTOMALIGN, r.Right, r.Top, 0, g.mw.Handle(), nil))
	switch cmd {
	case 1:
		p.Detach()
	case 2:
		p.Active.Save()
	case 3:
		n.Pinned = !n.Pinned
		p.Change(n)
	case 4:
		n.Todo = false
		n.Done = false
		syncTask(n)
		p.Change(n)
	case 5:
		p.Archive()
	default:
		if cmd >= 10 && cmd < 10+len(notes.Colors) {
			n.Color = cmd - 10
			paint(n.Color)
			p.Change(n)
		}
	}
}

func (g *etfGUI) editNote(n notes.Note) (*walk.MainWindow, *walk.TextEdit) {
	e := g.notes.Edit(n)
	if e == nil {
		return nil, nil
	}
	var w *walk.MainWindow
	var editor *walk.TextEdit
	var status *walk.Label
	var pin, todo, done *walk.CheckBox
	label := "归档"
	if n.Archived {
		label = "恢复"
	}
	e.Dispatch = g.uiSync
	e.Focus = func() { w.Show(); w.Activate(); editor.SetFocus() }
	update := func() {
		if status == nil {
			return
		}
		e.Note.Pinned = pin.Checked()
		e.Note.Todo = todo.Checked()
		if !e.Note.Todo {
			done.SetChecked(false)
		}
		done.SetEnabled(e.Note.Todo)
		e.Note.Done = done.Checked()
		e.Note.Text = editor.Text()
		e.Changed()
	}
	form := MainWindow{AssignTo: &w, Title: "ETF · 便签", Background: SolidColorBrush{Color: paper}, Font: Font{Family: "Microsoft YaHei UI", PointSize: 10}, Size: Size{Width: 420, Height: 320}, Layout: VBox{}, Children: []Widget{
		row(CheckBox{AssignTo: &pin, Text: "列表置顶", Checked: n.Pinned, OnClicked: update}, CheckBox{AssignTo: &todo, Text: "待办", Checked: n.Todo, OnClicked: update}, CheckBox{AssignTo: &done, Text: "已完成", Checked: n.Done, Enabled: n.Todo, OnClicked: update}, HSpacer{}),
		card(borderless{TextEdit{AssignTo: &editor, Text: strings.ReplaceAll(n.Text, "\n", "\r\n"), VScroll: true, OnTextChanged: update}, func() walk.Widget { return editor }}),
		row(Label{AssignTo: &status, Text: "仅保存在本机", TextColor: muted, EllipsisMode: EllipsisEnd, StretchFactor: 100}, PushButton{Text: label, OnClicked: func() { e.Note.Archived = !n.Archived; w.Close() }}, PushButton{Text: "保存", OnClicked: func() { e.Save() }}),
	}}
	if err := form.Create(); err != nil {
		e.Discard()
		g.setStatus(err.Error())
		return nil, nil
	}
	e.Status = func(s string) { status.SetText(s); status.SetToolTipText(s) }
	w.Closing().Attach(func(cancel *bool, _ walk.CloseReason) {
		if !e.Close() {
			if walk.MsgBox(w, "便签未保存", "无法保存这次修改，是否放弃未保存的内容并关闭？", walk.MsgBoxYesNo|walk.MsgBoxIconWarning|walk.MsgBoxDefButton2) == walk.DlgCmdYes {
				e.Discard()
				return
			}
			*cancel = true
			e.Note.Archived = n.Archived
		}
	})
	editor.SetFocus()
	return w, editor
}
