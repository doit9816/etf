// share.go - etf share: 把本地目录发布为 WebDAV 网络磁盘
// 远端可直接挂载为本地磁盘：
//   macOS:  Finder ⌘K → http://<虚拟IP>:9323/  （用户 etf，密码=网络秘钥）
//   Windows: net use Z: http://<虚拟IP>:9323/ /user:etf <网络秘钥>
package main

import (
	"flag"
	"fmt"
	"os"

	"etf/core"
)

func cmdShare(args []string) {
	fs := flag.NewFlagSet("share", flag.ExitOnError)
	port := fs.String("p", "9323", "监听端口")
	dir := fs.String("d", ".", "要共享的本地目录")
	ro := fs.Bool("ro", false, "只读共享（禁止远端写入/删除）")
	name, secret, nodes, vip, top := addNetworkFlags(fs)
	fs.Parse(args)

	pass := *secret
	if pass == "" {
		pass = core.DefaultSecret
	}

	localVIP := doEnsure(*name, pass, *nodes, *top, *vip)

	s, err := core.StartShare(localVIP, *port, *dir, pass, *ro, nil)
	if err != nil {
		fmt.Println("[share]", err)
		os.Exit(1)
	}
	fmt.Printf("[share] 远端挂载 → 用户: etf  密码: 网络秘钥\n")
	fmt.Printf("[share]   macOS:  Finder ⌘K 输入 %s\n", s.Addr)
	fmt.Printf("[share]   Windows: net use Z: %s /user:etf <网络秘钥>\n", s.Addr)

	select {} // 常驻
}
