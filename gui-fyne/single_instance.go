package main

import "net"

// 单实例哨兵端口：进程存活期间独占，避免多个 etf-gui 实例互相抢
// 接收(9321)/共享(9323)端口，导致「程序正忙」「地址已被占用」刷屏。
const singleInstancePort = "127.0.0.1:49321"

// acquireSingleInstance: 抢占哨兵端口。
// 返回非 nil 的释放函数表示抢占成功；返回 nil 表示已有实例在运行。
// 用端口而非文件锁，跨用户（root/普通用户）也一致，且进程退出自动释放。
func acquireSingleInstance() func() {
	ln, err := net.Listen("tcp", singleInstancePort)
	if err != nil {
		return nil
	}
	return func() { _ = ln.Close() }
}
