//go:build !windows

package svcmgr

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPrepareSystemServiceDirectoriesChownsExistingDataDir(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	configDir := filepath.Join(root, "config")
	for _, directory := range []string{dataDir, configDir} {
		if err := os.Mkdir(directory, 0o755); err != nil {
			t.Fatalf("create test directory %s: %v", directory, err)
		}
	}

	var chowned []string
	err := prepareSystemServiceDirectories([]string{configDir, dataDir}, dataDir, 1234, 5678,
		func(path string, uid, gid int) error {
			if uid != 1234 || gid != 5678 {
				t.Fatalf("chown(%s) received uid/gid %d/%d", path, uid, gid)
			}
			chowned = append(chowned, path)
			return nil
		})
	if err != nil {
		t.Fatalf("prepare service directories: %v", err)
	}
	if !reflect.DeepEqual(chowned, []string{dataDir}) {
		t.Fatalf("chowned directories = %v, want only existing data dir %s", chowned, dataDir)
	}
}
