//go:build !windows

package main

import (
	"os"
	"syscall"
)

// reExec replaces the current process image with the binary at exe.
// On Unix systems this uses syscall.Exec (an atomic replacement).
func reExec(exe string) error {
	stdoutPrintln(t("reexec_restarting"))
	return syscall.Exec(exe, os.Args, os.Environ())
}
