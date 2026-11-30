//go:build !windows

package tui

func runtimeIsWindows() bool { return false }

func outputCodePage() uint32 { return 0 }
