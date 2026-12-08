//go:build !windows && !darwin

// clip_other.go - 其它平台占位：剪贴板同步暂未接入
package core

import "errors"

var errClipUnsupported = errors.New("当前平台暂未接入剪贴板同步")

// ClipboardRead: 占位实现
func ClipboardRead() ClipReadResult { return ClipReadResult{} }

// ClipboardWrite: 占位实现
func ClipboardWrite(kind string, data []byte) error { return errClipUnsupported }
