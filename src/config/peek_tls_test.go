package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/apimgr/cairnbin/src/config"
)

func TestPeekServerSSLEnabledReadsMergedConfig(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(configPath, []byte("server:\n  ssl:\n    enabled: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dropInDir := filepath.Join(dir, "server.d")
	if err := os.Mkdir(dropInDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropInDir, "10-ssl.yml"), []byte("server:\n  ssl:\n    enabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !config.PeekServerSSLEnabled(configPath) {
		t.Fatal("PeekServerSSLEnabled() = false, want true from the merged drop-in")
	}
}
