package main

import (
	"testing"

	clientpaths "github.com/apimgr/cairnbin/src/client/paths"
)

func setConfigPathForTest(t *testing.T, path string) {
	t.Helper()
	previous := clientpaths.ActiveConfigPath
	clientpaths.ActiveConfigPath = path
	t.Cleanup(func() {
		clientpaths.ActiveConfigPath = previous
	})
}
