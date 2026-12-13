package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMergesYAMLDropInsInFilenameOrder(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(root, []byte("server:\n  address: 127.0.0.1\n  seo:\n    sitemap:\n      max_urls: 100\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dropDir := filepath.Join(dir, "server.d")
	if err := os.Mkdir(dropDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"10.yml":     "server:\n  address: 0.0.0.0\n  seo:\n    sitemap:\n      max_urls: 200\n",
		"20.yaml":    "server:\n  address: 127.0.0.2\n",
		"hidden.yml": "server:\n  address: should-not-load\n",
	} {
		if name == "hidden.yml" {
			name = ".hidden.yml"
		}
		if err := os.WriteFile(filepath.Join(dropDir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := LoadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Address != "127.0.0.2" {
		t.Fatalf("address = %q", cfg.Server.Address)
	}
	if cfg.Server.SEO.Sitemap.MaxURLs != 200 {
		t.Fatalf("max_urls = %d", cfg.Server.SEO.Sitemap.MaxURLs)
	}
	if !cfg.IsDropInOverride("server.address") {
		t.Fatal("address provenance should identify drop-in")
	}
}

func TestLoadSkipsInvalidDropInValuesAndUsesLowerLayer(t *testing.T) {
	for _, content := range []string{
		"server:\n  address: a\n  address: b\n",
		"server:\n  address: [invalid]\n",
	} {
		dir := t.TempDir()
		root := filepath.Join(dir, "server.yml")
		if err := os.WriteFile(root, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		dropDir := filepath.Join(dir, "server.d")
		if err := os.Mkdir(dropDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dropDir, "broken.yml"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadFile(root)
		if err != nil {
			t.Fatalf("LoadFile should skip an invalid drop-in: %v", err)
		}
		if cfg.Server.Address != "[::]" {
			t.Fatalf("invalid drop-in overrode lower-layer default: %q", cfg.Server.Address)
		}
	}
}

func TestInvalidBooleanDropInFallsThroughToRoot(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(root, []byte("web:\n  csrf:\n    enabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dropDir := filepath.Join(dir, "server.d")
	if err := os.Mkdir(dropDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropDir, "10-invalid.yml"), []byte("web:\n  csrf:\n    enabled: perhaps\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Server.CSRF.Enabled || cfg.SourceFile("web.csrf.enabled") != root {
		t.Fatalf("invalid boolean did not fall through to root: enabled=%t source=%q", cfg.Server.CSRF.Enabled, cfg.SourceFile("web.csrf.enabled"))
	}
}

func TestSemanticallyInvalidDropInFallsThroughToRoot(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(root, []byte("token:\n  max_linked: 9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dropDir := filepath.Join(dir, "server.d")
	if err := os.Mkdir(dropDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropDir, "10-invalid.yml"), []byte("token:\n  max_linked: 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Tokens.MaxLinked != 9 || cfg.SourceFile("token.max_linked") != root {
		t.Fatalf("invalid semantic value did not fall through to root: max_linked=%d source=%q", cfg.Server.Tokens.MaxLinked, cfg.SourceFile("token.max_linked"))
	}
}

func TestLoadSecuresWritableDropInBeforeReading(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(root, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dropDir := filepath.Join(dir, "server.d")
	if err := os.Mkdir(dropDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dropIn := filepath.Join(dropDir, "10-listener.yml")
	if err := os.WriteFile(dropIn, []byte("server:\n  address: 127.0.0.2\n"), 0o666); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Address != "127.0.0.2" {
		t.Fatalf("address = %q, want secured drop-in value", cfg.Server.Address)
	}
	info, err := os.Stat(dropIn)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("drop-in permissions = %#o, want 0600", got)
	}
}

func TestLoadReadsExternalSymlinkedDropInWithoutChangingTarget(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(root, []byte("server:\n  address: 127.0.0.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "server.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "external.yml")
	data := []byte("server:\n  address: 127.0.0.2\n")
	if err := os.WriteFile(target, data, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "server.d", "10-external.yml")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Address != "127.0.0.2" {
		t.Errorf("address = %q, want external symlink value", cfg.Server.Address)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(data) {
		t.Errorf("symlink target content changed: got %q, want %q", got, data)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o644 {
		t.Errorf("symlink target mode = %04o, want unchanged 0644", got)
	}
}

func TestSEOFeedDefaultsAndValidation(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Server.SEO.Feed.MaxItems != 50 {
		t.Fatalf("feed max_items default = %d", cfg.Server.SEO.Feed.MaxItems)
	}
	if cfg.Server.SEO.Feed.Title != "Cairnbin" {
		t.Fatalf("feed title default = %q", cfg.Server.SEO.Feed.Title)
	}
	cfg.Server.SEO.Feed.MaxItems = 201
	Validate(cfg)
	if cfg.Server.SEO.Feed.MaxItems != 50 {
		t.Fatalf("invalid feed max_items = %d", cfg.Server.SEO.Feed.MaxItems)
	}
}

func TestSettingsRemainInTheirOriginalConfigurationFiles(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "server.yml")
	dropDir := filepath.Join(dir, "server.d")
	if err := os.Mkdir(dropDir, 0o700); err != nil {
		t.Fatal(err)
	}
	rootData := []byte("branding:\n  title: Base\n")
	dropData := []byte("branding:\n  tagline: Override\n")
	if err := os.WriteFile(root, rootData, 0o600); err != nil {
		t.Fatal(err)
	}
	dropIn := filepath.Join(dropDir, "20-branding.yml")
	if err := os.WriteFile(dropIn, dropData, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Branding.Title != "Base" || cfg.Server.Branding.Tagline != "Override" {
		t.Fatalf("merged branding = %q / %q", cfg.Server.Branding.Title, cfg.Server.Branding.Tagline)
	}
	gotRoot, err := os.ReadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	gotDropIn, err := os.ReadFile(dropIn)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotRoot) != string(rootData) || string(gotDropIn) != string(dropData) {
		t.Fatalf("configuration sources changed during load: root=%q drop-in=%q", gotRoot, gotDropIn)
	}
}

func TestLegacyYAMLDropInDirectoryRenamesToServerD(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "server.yml")
	legacyDir := filepath.Join(dir, "yaml.d")
	if err := os.WriteFile(root, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacyFile := filepath.Join(legacyDir, "custom.yml")
	if err := os.WriteFile(legacyFile, []byte("server:\n  address: 127.0.0.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Address != "127.0.0.7" {
		t.Fatalf("address = %q", cfg.Server.Address)
	}
	if _, err := os.Stat(filepath.Join(dir, "server.d", "custom.yml")); err != nil {
		t.Fatalf("legacy drop-in was not renamed: %v", err)
	}
	if _, err := os.Stat(legacyDir); !os.IsNotExist(err) {
		t.Fatalf("legacy directory remains after successful rename: %v", err)
	}
}

func TestSecretMigrationMovesDropInValuesAndRemovesDuplicates(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "server.yml")
	dropDir := filepath.Join(dir, "server.d")
	if err := os.Mkdir(dropDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root, []byte("server:\n  token: root-token\n  cache:\n    password: root-cache\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets.yml"), []byte("server:\n  token: saved-token\n  cache:\n    password: saved-cache\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dropIn := filepath.Join(dropDir, "10-operator.yml")
	if err := os.WriteFile(dropIn, []byte("server:\n  notifications:\n    email:\n      smtp:\n        password: smtp-secret\n  token: dropin-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateRuntimeSecrets(root); err != nil {
		t.Fatalf("migrate secrets: %v", err)
	}
	secretBytes, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	secretText := string(secretBytes)
	for _, expected := range []string{"saved-token", "saved-cache", "smtp-secret"} {
		if !strings.Contains(secretText, expected) {
			t.Errorf("secrets.yml does not contain %q: %s", expected, secretText)
		}
	}
	for _, path := range []string{root, dropIn} {
		contents, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{"root-token", "dropin-token", "root-cache", "smtp-secret"} {
			if strings.Contains(string(contents), forbidden) {
				t.Errorf("secret %q remains in %s: %s", forbidden, path, contents)
			}
		}
	}
}
