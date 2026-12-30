package notes

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBook(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.json")
	b, err := load(path)
	if err != nil {
		t.Fatal(err)
	}
	save := func(n *Note) {
		t.Helper()
		if err := b.Save(n); err != nil {
			t.Fatal(err)
		}
	}
	a := Note{Text: "ETF\r\n测试", Todo: true, Pinned: true}
	save(&a)
	stale := a
	save(&Note{Text: "另一条"})
	if b.List("", false, false)[0].ID != a.ID || len(b.List("etf", false, true)) != 1 {
		t.Fatal("filter")
	}
	a.Done = true
	save(&a)
	if b.Save(&stale) == nil || len(b.List("", false, true)) != 0 {
		t.Fatal("stale or done")
	}
	a.Archived = true
	save(&a)
	b, err = load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.List("", false, false)) != 1 || b.List("", true, false)[0].Text != "ETF\n测试" {
		t.Fatal("restore")
	}
	a.Archived = false
	save(&a)
	if len(b.List("", false, false)) != 2 || b.Save(&Note{Text: " "}) == nil {
		t.Fatal("archive")
	}
	if err = os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = load(path); err == nil {
		t.Fatal("broken file accepted")
	}
}
