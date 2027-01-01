//go:build !linux && !windows && !darwin

package main

// guiAvailable reports whether a native GUI can be launched on this platform.
func guiAvailable() bool {
	return false
}
