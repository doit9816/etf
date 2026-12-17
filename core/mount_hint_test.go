package core

import "testing"

func TestExplainNetUse(t *testing.T) {
	cases := []struct{ out, want string }{
		{"发生系统错误 67。\n\n找不到网络名。", "对方共享不可用"},
		{"发生系统错误 53。\n\n找不到网络路径。", "找不到网络路径"},
		{"发生系统错误 5。\n\n拒绝访问。", "拒绝访问"},
		{"发生系统错误 1219。\n\n不允许一个用户使用一个以上用户名与服务器或共享资源建立多个连接。", "已存在到该共享的连接"},
		{"发生系统错误 1326。\n\n用户名或密码不正确。", "用户名或密码不正确"},
		{"发生系统错误 85。\n\n本地设备名已在使用中。", "已被占用"},
		{"System error 67 has occurred.\n\nThe network name cannot be found.", "对方共享不可用"},
		{"", "挂载失败"},
	}
	for _, c := range cases {
		got := explainNetUse(c.out, "http://10.126.126.1:9323/", "Z")
		if !contains(got, c.want) {
			t.Errorf("out=%q\n  got =%q\n  want包含=%q", c.out, got, c.want)
		} else {
			t.Logf("OK  %-28q → %s", tailLine(c.out), got)
		}
	}
}

func TestExplainDarwin(t *testing.T) {
	cases := []struct{ out, want string }{
		{"execution error: 已挂载 (-5014)", "已经挂载"},
		{"execution error: User canceled. (-128)", "已取消"},
		{"29:74: execution error: “Finder”遇到一个错误：无法完成此操作。 (-36)", "系统拒绝挂载"},
	}
	for _, c := range cases {
		got := explainDarwinMount(c.out, "http://10.126.126.1:9323/")
		if !contains(got, c.want) {
			t.Errorf("out=%q got=%q want包含=%q", c.out, got, c.want)
		} else {
			t.Logf("OK  %q → %s", c.out, got)
		}
	}
}
