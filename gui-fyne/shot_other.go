//go:build !darwin && !windows

// shot_other.go - Linux 等平台的占位实现：截屏/贴图/热键暂未接入
package main

import (
	"errors"

	"fyne.io/fyne/v2"
)

var errUnsupported = errors.New("当前平台暂未接入截屏（目前支持 macOS）")

func platformCaptureInteractive() (string, error) { return "", errUnsupported }
func platformCopyImage(path string) error         { return errUnsupported }
func platformCaptureFull() (string, error)        { return "", errUnsupported }
func platformClipboardImage() string              { return "" }
func platformPin(path string, size fyne.Size) error {
	return errUnsupported
}
func platformHidePins(hide bool)  {}
func platformClosePins()          {}
func platformRegisterHotkey(id int, spec string, fn func()) error { return errUnsupported }
func platformUnregisterAll()                                      {}
func platformHasScreenPermission() bool                           { return true }
func platformRequestScreenPermission()                            {}
