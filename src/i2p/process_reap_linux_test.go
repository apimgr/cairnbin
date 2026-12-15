//go:build linux

package i2p

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

func TestReapStaleI2PdDoesNotKillUnrelatedProcess(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "i2pd.pid")
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := reapStaleI2Pd(pidPath, "/bin/false", "/private/i2pd.conf", "/private/i2p"); err != nil {
		t.Fatalf("reapStaleI2Pd: %v", err)
	}
	if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
		t.Fatalf("stale pid file still exists: %v", err)
	}
	if err := syscall.Kill(os.Getpid(), 0); err != nil {
		t.Fatalf("test process was affected: %v", err)
	}
}
