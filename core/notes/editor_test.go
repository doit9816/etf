package notes

import (
	"path/filepath"
	"testing"
	"time"
)

func TestPendingEdits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.json")
	book, err := load(path)
	if err != nil {
		t.Fatal(err)
	}
	saves := 0
	board := Board{Book: book, Refresh: func() { saves++ }}
	e := board.Edit(Note{})
	queue := make(chan func(), 3)
	e.Dispatch = func(f func()) { queue <- f }
	e.Status = func(string) {}
	focused := false
	e.Focus = func() { focused = true }
	next := func() func() {
		t.Helper()
		select {
		case f := <-queue:
			return f
		case <-time.After(4 * time.Second):
			t.Fatal("autosave timeout")
			return nil
		}
	}
	e.Note.Text = "first"
	e.Changed()
	pending := next()
	e.Note.Text = "second"
	e.Changed()
	pending()
	if saves != 0 {
		t.Fatal("outdated timer fired")
	}
	next()()
	if saves != 1 || e.Note.ID == 0 {
		t.Fatal("autosave")
	}
	if board.Edit(e.Note) != nil || !focused {
		t.Fatal("duplicate window")
	}
	e.Note.Text = "final"
	e.Changed()
	if !e.Close() {
		t.Fatal("close")
	}
	b, err := load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.items) != 1 || b.items[0].Text != "final" {
		t.Fatal("last edit lost")
	}
}
