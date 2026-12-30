// Package notes stores private, local-only text notes. All calls run on the UI thread.
package notes

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type Note struct {
	ID                           int64
	Text, Title                  string
	Color                        int
	Pinned, Todo, Done, Archived bool
	Updated                      time.Time
}

func (n Note) Summary() string {
	prefix := ""
	if n.Pinned {
		prefix = "置顶 · "
	}
	if n.Todo {
		if n.Done {
			prefix += "已完成 · "
		} else {
			prefix += "待办 · "
		}
	}
	name := strings.TrimSpace(n.Title)
	if name == "" {
		name, _, _ = strings.Cut(strings.TrimSpace(n.Text), "\n")
	}
	if name == "" {
		name = "无标题"
	}
	r := []rune(name)
	if len(r) > 32 {
		r = append(r[:32], '…')
	}
	return prefix + string(r)
}

func (n Note) Empty() bool {
	return strings.TrimSpace(n.Text) == "" && strings.TrimSpace(n.Title) == ""
}

type Book struct {
	path  string
	items []Note
	next  int64
}

func Open() (*Book, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return load(filepath.Join(dir, "etf", "notes.json"))
}

func load(path string) (*Book, error) {
	b := &Book{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &b.items); err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	for _, n := range b.items {
		if n.ID <= 0 || seen[n.ID] {
			return nil, fmt.Errorf("便签编号异常，已停止写入")
		}
		seen[n.ID] = true
		if n.ID > b.next {
			b.next = n.ID
		}
	}
	return b, nil
}

func (b *Book) List(query string, archived, pending bool) []Note {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []Note
	for _, n := range b.items {
		if n.Archived != archived || pending && (!n.Todo || n.Done) || !strings.Contains(strings.ToLower(n.Title+"\n"+n.Text), q) {
			continue
		}
		out = append(out, n)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		return out[i].Updated.After(out[j].Updated)
	})
	return out
}

// Save only publishes the new state after the replacement succeeds.
func (b *Book) Save(n *Note) error {
	if n.ID == 0 && n.Empty() {
		return errors.New("便签内容不能为空，可使用归档收起旧便签")
	}
	v := *n
	v.Text = strings.ReplaceAll(v.Text, "\r\n", "\n")
	v.Done = v.Todo && v.Done
	items := append([]Note(nil), b.items...)
	i := 0
	if v.ID == 0 {
		v.ID = b.next + 1
		i = len(items)
		items = append(items, v)
	} else {
		for i < len(items) && items[i].ID != v.ID {
			i++
		}
		if i == len(items) || !items[i].Updated.Equal(v.Updated) {
			return errors.New("便签已更改，请重新打开")
		}
		if items[i] == v {
			*n = v
			return nil
		}
	}
	v.Updated = time.Now()
	items[i] = v
	dir := filepath.Dir(b.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".notes-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(items)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), b.path); err != nil {
		return err
	}
	b.items = items
	if v.ID > b.next {
		b.next = v.ID
	}
	*n = v
	return nil
}
