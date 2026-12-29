package core

import (
	"strings"
	"testing"
)

func TestListDesktopDrives(t *testing.T) {
	a, b := `\\10.0.0.1@9323\DavWWWRoot`, `\\10.0.0.2@9323\DavWWWRoot`
	targets := map[string]string{"M:": a, "Z:": a, "Y:": b, "W:": "other"}
	rows, free := listDesktopDrives(1<<23, func(k string) string { return targets[k] }, func(k string) string { return map[string]string{"M": a, "Y": b}[k] })
	if len(rows) != 3 || free != "V" || !strings.Contains(rows[0], "仅查看") || !strings.Contains(rows[1], "10.0.0.2:9323") {
		t.Fatal(rows, free)
	}
}
