package core

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestLogDisplayLimits(t *testing.T) {
	msg := "下载失败: read tcp 10.0.0.171:41618->185.199.111.133:443: wsarecv:\r\n A connection attempt failed"
	if got := StatusLine(msg); strings.ContainsAny(got, "\r\n") || !strings.Contains(got, "wsarecv: A") {
		t.Fatal(got)
	}
	for _, s := range []string{strings.Repeat(msg+"\r\n", 600), strings.Repeat("错误信息🙂", 9000)} {
		got := RecentLog(s + "最新记录\r\n")
		if len(got) > 24000 || !utf8.ValidString(got) || !strings.HasSuffix(got, "最新记录\r\n") {
			t.Fatal("invalid log tail")
		}
	}
}
