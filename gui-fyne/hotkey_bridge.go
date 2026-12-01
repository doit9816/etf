//go:build darwin

// hotkey_bridge.go - 把 Carbon 热键事件转回 Go。
// 单独一个文件，因为 cgo 要求 //export 所在文件的前言只能有声明。
package main

/*
#include <stdlib.h>
*/
import "C"

//export goHotkeyDispatch
func goHotkeyDispatch(id C.int) {
	if fn, ok := hotkeyFns[int(id)]; ok {
		go fn() // 不能在 Carbon 事件回调里做 UI 操作
	}
}
