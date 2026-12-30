package notes

import (
	"time"
)

// Board owns the open editors for one desktop session.
type Board struct {
	Pane    *Pane
	Book    *Book
	Refresh func()
	New     func()
	open    map[*Editor]bool
}

func (b *Board) Edit(n Note) *Editor {
	if b.open == nil {
		b.open = make(map[*Editor]bool)
	}
	if n.ID != 0 {
		for e := range b.open {
			if e.Note.ID == n.ID {
				e.Focus()
				return nil
			}
		}
	}
	e := &Editor{Note: n, board: b}
	b.open[e] = true
	return e
}

func (b *Board) Flush() bool {
	for e := range b.open {
		if !e.Save() {
			e.Focus()
			return false
		}
	}
	return true
}

type Editor struct {
	Note       Note
	Focus      func()
	Status     func(string)
	Dispatch   func(func())
	board      *Board
	timer      *time.Timer
	generation int
}

func (e *Editor) Changed() {
	e.cancel()
	gen := e.generation
	e.Status("编辑中…")
	e.timer = time.AfterFunc(500*time.Millisecond, func() {
		e.Dispatch(func() {
			if gen == e.generation {
				e.Save()
			}
		})
	})
}
func (e *Editor) cancel() {
	e.generation++
	if e.timer != nil {
		e.timer.Stop()
	}
}
func (e *Editor) Save() bool {
	e.cancel()
	if e.Note.ID == 0 && e.Note.Empty() {
		e.Status("仅保存在本机")
		return true
	}
	if err := e.board.Book.Save(&e.Note); err != nil {
		e.Status("未保存：" + err.Error())
		return false
	}
	e.Status("已保存到本机")
	e.board.Refresh()
	return true
}
func (e *Editor) Close() bool {
	if !e.Save() {
		return false
	}
	delete(e.board.open, e)
	return true
}
func (e *Editor) Discard() {
	e.cancel()
	delete(e.board.open, e)
}
