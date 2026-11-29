//go:build !windows

package maintenance_test

import (
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/apimgr/cairnbin/src/maintenance"
)

func TestRootBackupIsOwnedByServiceAccount(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("root-run ownership contract")
	}
	account, err := user.Lookup("cairnbin")
	if err != nil {
		t.Skip("service account is not installed in this test environment")
	}
	wantUID, err := strconv.Atoi(account.Uid)
	if err != nil {
		t.Fatal(err)
	}
	wantGID, err := strconv.Atoi(account.Gid)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	backupDir := filepath.Join(root, "backup")
	for _, dir := range []string{configDir, filepath.Join(dataDir, "db"), backupDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server:\n  mode: production\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := maintenance.Backup(maintenance.BackupOptions{
		ConfigDir: configDir,
		DataDir:   dataDir,
		BackupDir: backupDir,
	}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("backup directory contains %d entries, want 1", len(entries))
	}
	for _, path := range []string{backupDir, filepath.Join(backupDir, entries[0].Name())} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			t.Fatalf("stat type %T does not expose Unix ownership", info.Sys())
		}
		if int(stat.Uid) != wantUID || int(stat.Gid) != wantGID {
			t.Errorf("%s owner = %d:%d, want %d:%d", path, stat.Uid, stat.Gid, wantUID, wantGID)
		}
	}
}
