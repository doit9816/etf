// mount.go - etf mount / etf umount：命令行挂载/卸载远端共享磁盘
// 便于无 GUI 环境（服务器、SSH）以及排查挂载问题时使用。
package main

import (
	"flag"
	"fmt"
	"os"

	"etf/core"
)

func cmdMount(args []string) {
	fs := flag.NewFlagSet("mount", flag.ExitOnError)
	to := fs.String("to", "", "共享端地址：虚拟IP:端口（如 10.126.126.2:9323）")
	pass := fs.String("pass", "", "网络密码（不填用内置秘钥）")
	drive := fs.String("drive", "", "Windows 盘符（默认 Z）")
	fs.Parse(args)
	if *to == "" {
		fmt.Println("用法: etf mount -to <虚拟IP:端口> [-pass 密码] [-drive Z]")
		os.Exit(1)
	}
	p := *pass
	if p == "" {
		p = core.DefaultSecret
	}
	logf := func(f string, a ...any) { fmt.Printf("[挂载] "+f+"\n", a...) }
	res, err := core.MountRemote(*to, p, *drive, logf)
	if err != nil {
		fmt.Println("[挂载] 失败:", err)
		os.Exit(1)
	}
	fmt.Println("[挂载]", res)
}

func cmdUnmount(args []string) {
	fs := flag.NewFlagSet("umount", flag.ExitOnError)
	drive := fs.String("drive", "", "Windows 盘符（默认 Z）")
	fs.Parse(args)
	logf := func(f string, a ...any) { fmt.Printf("[卸载] "+f+"\n", a...) }
	res, err := core.UnmountRemote(*drive, logf)
	if err != nil {
		fmt.Println("[卸载] 失败:", err)
		os.Exit(1)
	}
	fmt.Println("[卸载]", res)
}
