package core

import "strings"

// StatusLine keeps multiline diagnostics out of single-line status widgets.
func StatusLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// RecentLog bounds only the display copy. Trim on line boundaries to keep UTF-8 intact.
func RecentLog(s string) string {
	const limit = 24000
	if len(s) <= limit {
		return s
	}
	tail := s[len(s)-limit*3/4:]
	if i := strings.IndexByte(tail[:len(tail)-1], '\n'); i >= 0 {
		return tail[i+1:]
	}
	for len(tail) > 0 && tail[0]&0xc0 == 0x80 {
		tail = tail[1:]
	}
	return "…" + tail
}
