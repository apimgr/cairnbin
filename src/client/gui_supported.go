//go:build linux || windows || darwin

package main

import (
	"github.com/apimgr/cairnbin/src/client/gui"
)

// guiAvailable reports whether a supported native GUI backend can launch in
// the current display session.
func guiAvailable() bool {
	return gui.IsGUIAvailable()
}
