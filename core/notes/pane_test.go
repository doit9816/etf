package notes

import (
	"path/filepath"
	"testing"
)

func TestPaneSwitch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.json")
	book, err := load(path)
	if err != nil {
		t.Fatal(err)
	}
	b := &Board{Book: book}
	p := &Pane{Board: b, Show: func(Note) {}, List: func(int) {}, Status: func(string) {}, Focus: func() {}, Dispatch: func(func()) {}}
	b.Refresh = p.Refresh
	p.Refresh()
	p.Change(Note{Title: "测试", Text: "第一条", Color: 3})
	p.New()
	p.Change(Note{Text: "第二条"})
	p.Select(0)
	if p.Active.Note.Title != "测试" || p.Active.Note.Color != 3 {
		t.Fatal("selection")
	}
	p.Archive()
	p.Archived = true
	p.Refresh()
	p.Select(0)
	p.Archive()
	got, err := load(path)
	if err != nil || len(got.List("", false, false)) != 2 || len(got.List("测试", false, false)) != 1 {
		t.Fatal("restore", err)
	}
}
