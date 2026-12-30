package notes

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

var Colors = []string{"默认", "薄荷", "奶黄", "雾蓝", "樱粉"}

func (n Note) Shade() int {
	if n.Color < 0 || n.Color >= len(Colors) {
		return 0
	}
	return n.Color
}
func (n Note) Info() string {
	stamp := "新便签"
	if !n.Updated.IsZero() {
		stamp = n.Updated.Local().Format("01-02 15:04") + " 更新"
	}
	return fmt.Sprintf("%s   ·   %d 字", stamp, utf8.RuneCountInString(strings.ReplaceAll(n.Text, "\r\n", "\n")))
}

// Pane keeps selection by ID even when a save changes the sort order.
type Pane struct {
	Board                   *Board
	Active                  *Editor
	Rows                    []Note
	Query                   string
	Archived, Pending, Busy bool
	Show                    func(Note)
	List                    func(int)
	Status                  func(string)
	Focus                   func()
	Dispatch                func(func())
	Pop                     func(Note)
}

func (p *Pane) Refresh() {
	if p.Busy {
		return
	}
	p.Busy = true
	defer func() { p.Busy = false }()
	p.Rows = p.Board.Book.List(p.Query, p.Archived, p.Pending)
	if p.Active == nil {
		n := Note{}
		if len(p.Rows) > 0 {
			n = p.Rows[0]
		}
		p.attach(n)
	}
	idx := -1
	for i, n := range p.Rows {
		if p.Active != nil && p.Active.Note.ID == n.ID {
			idx = i
		}
	}
	p.List(idx)
}
func (p *Pane) attach(n Note) {
	e := p.Board.Edit(n)
	if e == nil {
		return
	}
	e.Focus = p.Focus
	e.Dispatch = p.Dispatch
	e.Status = p.Status
	p.Active = e
	p.Show(n)
	p.Status("本机便签")
}
func (p *Pane) Select(i int) {
	if p.Busy || i < 0 || i >= len(p.Rows) {
		return
	}
	n := p.Rows[i]
	if p.Active.Note.ID != n.ID {
		p.switchTo(n)
	}
}
func (p *Pane) switchTo(n Note) bool {
	if p.Busy {
		return false
	}
	p.Busy = true
	if !p.Active.Save() {
		p.Busy = false
		p.Refresh()
		return false
	}
	prev := p.Active
	p.attach(n)
	if p.Active != prev {
		prev.Discard()
	}
	p.Busy = false
	p.Refresh()
	return p.Active != prev
}
func (p *Pane) New() {
	if p.switchTo(Note{}) {
		p.Focus()
	}
}
func (p *Pane) Detach() {
	if !p.Active.Save() {
		return
	}
	n := p.Active.Note
	if p.switchTo(Note{}) {
		p.Pop(n)
	}
}
func (p *Pane) Archive() {
	e := p.Active
	if e.Note.ID == 0 && e.Note.Empty() {
		p.Status("请先填写内容")
		return
	}
	e.Note.Archived = !e.Note.Archived
	if !e.Save() {
		e.Note.Archived = !e.Note.Archived
		return
	}
	p.switchTo(Note{})
}
func (p *Pane) Change(n Note) {
	if p.Busy || p.Active == nil {
		return
	}
	n.ID = p.Active.Note.ID
	n.Updated = p.Active.Note.Updated
	n.Archived = p.Active.Note.Archived
	if !n.Todo {
		n.Done = false
	}
	p.Active.Note = n
	p.Active.Changed()
}
