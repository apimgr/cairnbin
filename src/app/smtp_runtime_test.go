package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/apimgr/cairnbin/src/config"
)

func TestDetectedSMTPStaysInMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.yml")
	original := []byte("server:\n  notifications:\n    email:\n      smtp_host: \"\"\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	if !applyDetectedSMTP(cfg, "127.0.0.1", 587) {
		t.Fatal("detected endpoint was not applied")
	}
	if cfg.Server.Notifications.Email.SMTP.Host != "127.0.0.1" || cfg.Server.Notifications.Email.SMTP.Port != 587 || !cfg.Server.Notifications.Email.Enabled {
		t.Fatalf("in-memory SMTP state = %+v", cfg.Server.Notifications.Email)
	}
	stored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(original) {
		t.Fatalf("SMTP auto-detection changed server.yml: %q", stored)
	}
}

func TestDetectedSMTPDoesNotOverrideConfiguredEndpoint(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Notifications.Email.SMTP.Host = "mail.example.test"
	cfg.Server.Notifications.Email.SMTP.Port = 25
	if applyDetectedSMTP(cfg, "127.0.0.1", 587) {
		t.Fatal("auto-detection replaced an operator-configured endpoint")
	}
	if cfg.Server.Notifications.Email.SMTP.Host != "mail.example.test" || cfg.Server.Notifications.Email.SMTP.Port != 25 {
		t.Fatalf("configured SMTP endpoint changed: %+v", cfg.Server.Notifications.Email.SMTP)
	}
}
