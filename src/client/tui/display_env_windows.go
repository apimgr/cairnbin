//go:build windows

package tui

import "syscall"

func runtimeIsWindows() bool { return true }

func outputCodePage() uint32 {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	getConsoleOutputCP := kernel32.NewProc("GetConsoleOutputCP")
	codePage, _, _ := getConsoleOutputCP.Call()
	return uint32(codePage)
}
