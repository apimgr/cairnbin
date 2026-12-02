package server

import (
	"os"
	"path/filepath"
)

func diskProbeDir(dataDir string) string {
	if dataDir != "" {
		return dataDir
	}
	return os.TempDir()
}

func diskProbeWrite(dir string) bool {
	file, err := os.CreateTemp(dir, ".health-probe-")
	if err != nil {
		return false
	}
	path := file.Name()
	ok := file.Chmod(0o600) == nil
	if ok {
		_, err = file.Write([]byte("health"))
		ok = err == nil
	}
	if err := file.Close(); err != nil {
		ok = false
	}
	if err := os.Remove(filepath.Clean(path)); err != nil {
		ok = false
	}
	return ok
}
