//go:build !linux

package i2p

import "os/exec"

func setParentDeathSignal(*exec.Cmd) {}

func reapStaleI2Pd(string, string, string, string) error { return nil }
