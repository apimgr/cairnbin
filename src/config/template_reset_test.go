package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadStoredSpecVersion(t *testing.T) {
	dir := t.TempDir()
	if exists, version, err := ReadStoredSpecVersion(dir); err != nil || exists || version != "" {
		t.Fatalf("missing configuration version = %t, %q, %v", exists, version, err)
	}
	path := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(path, []byte("server:\n  spec_version: '202612311651'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if exists, version, err := ReadStoredSpecVersion(dir); err != nil || !exists || version != "202612311651" {
		t.Fatalf("stored configuration version = %t, %q, %v", exists, version, err)
	}
}

func TestSpecVersionAndResetMatchProjectFiles(t *testing.T) {
	ai, err := os.ReadFile(filepath.Join("..", "..", "AI.md"))
	if err != nil {
		t.Fatal(err)
	}
	const titlePrefix = "# {PROJECT_NAME} GO API Specification - 0.0."
	title := strings.SplitN(string(ai), "\n", 2)[0]
	if version := strings.TrimPrefix(title, titlePrefix); version == title || version != SpecVersion {
		t.Fatalf("SpecVersion = %q, AI.md title version = %q", SpecVersion, version)
	}
	spec, err := os.ReadFile(filepath.Join("..", "..", "SPEC.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := strings.SplitN(string(spec), "## App reset", 2)
	configured := false
	if len(section) == 2 {
		for _, line := range strings.Split(section[1], "\n") {
			key, value, ok := strings.Cut(line, ":")
			if ok && strings.TrimSpace(key) == "app_reset" {
				configured = ParseBoolOrDefault("SPEC.md app_reset", strings.TrimSpace(value), false)
				break
			}
		}
	}
	if configured != AppReset {
		t.Fatalf("AppReset = %t, SPEC.md app_reset = %t", AppReset, configured)
	}
}

func TestEffectiveSpecVersionDefersFutureResetCutoff(t *testing.T) {
	cutoff := "202701010000"
	beforeCutoff := time.Date(2026, time.December, 31, 23, 59, 0, 0, time.UTC)
	afterCutoff := beforeCutoff.Add(time.Minute)
	if got := effectiveSpecVersion("202612311520", cutoff, true, beforeCutoff); got != "202612311520" {
		t.Fatalf("spec version before future cutoff = %q", got)
	}
	if got := effectiveSpecVersion("202612311520", cutoff, true, afterCutoff); got != cutoff {
		t.Fatalf("spec version after cutoff = %q", got)
	}
	if got := effectiveSpecVersion("202612311520", cutoff, false, afterCutoff); got != "202612311520" {
		t.Fatalf("spec version with reset disabled = %q", got)
	}
}

func TestResetOutdatedManagedConfig(t *testing.T) {
	dir := t.TempDir()
	for path, data := range map[string]string{
		"server.yml":            "server:\n  spec_version: '202612301450'\n  port: '9000'\ndb:\n  driver: postgres\n  url: postgres://db.example.test/cairnbin\n  cache:\n    type: valkey\n",
		"secrets.yml":           "server:\n  operator_token: old-token\ndb:\n  password: db-secret\n",
		"server.d/20-extra.yml": "branding:\n  title: Old title\n",
		"yaml.d/old.yml":        "server:\n  mode: debug\n",
		"server.yaml":           "server:\n  port: '9001'\n",
	} {
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	reset, version, err := ResetOutdatedManagedConfig(dir)
	if err != nil {
		t.Fatalf("ResetOutdatedManagedConfig: %v", err)
	}
	if !reset || version != "202612301450" {
		t.Fatalf("reset = %t, recorded version = %q", reset, version)
	}
	serverData, err := os.ReadFile(filepath.Join(dir, "server.yml"))
	if err != nil || strings.Contains(string(serverData), "port:") || strings.Contains(string(serverData), "spec_version") || !strings.Contains(string(serverData), "postgres://db.example.test/cairnbin") {
		t.Errorf("reset server configuration did not retain only connection settings: %s (%v)", serverData, err)
	}
	secretData, err := os.ReadFile(filepath.Join(dir, "secrets.yml"))
	if err != nil || strings.Contains(string(secretData), "old-token") || !strings.Contains(string(secretData), "db-secret") {
		t.Errorf("reset secrets file did not retain database credentials only: %s (%v)", secretData, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "server.yaml")); !os.IsNotExist(err) {
		t.Errorf("legacy server.yaml remains: %v", err)
	}
	for _, path := range []string{"server.d", "yaml.d"} {
		entries, err := os.ReadDir(filepath.Join(dir, path))
		if err != nil || len(entries) != 0 {
			t.Errorf("managed config directory %s entries = %v, err = %v", path, entries, err)
		}
	}
}

func TestResetOutdatedManagedConfigKeepsCutoffVersion(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "server.yml")
	currentVersion := CurrentSpecVersion()
	if err := os.WriteFile(root, []byte("server:\n  spec_version: '"+currentVersion+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dropIns := filepath.Join(dir, "server.d")
	if err := os.Mkdir(dropIns, 0o700); err != nil {
		t.Fatal(err)
	}

	reset, version, err := ResetOutdatedManagedConfig(dir)
	if err != nil {
		t.Fatalf("ResetOutdatedManagedConfig: %v", err)
	}
	if reset || version != currentVersion {
		t.Fatalf("reset = %t, recorded version = %q", reset, version)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("server.yml was removed: %v", err)
	}
	if _, err := os.Stat(dropIns); err != nil {
		t.Fatalf("server.d was removed: %v", err)
	}
}

func TestResetManagedConfigUsesDatabaseVersion(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(root, []byte("server:\n  spec_version: '"+ResetCutoff+"'\n  port: '9000'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	reset, err := ResetManagedConfig(dir, "202612300000")
	if err != nil {
		t.Fatalf("ResetManagedConfig: %v", err)
	}
	if !reset {
		t.Fatal("configuration was not reset for an outdated database marker")
	}
	data, err := os.ReadFile(root)
	if err != nil || strings.Contains(string(data), "spec_version") || strings.Contains(string(data), "port:") {
		t.Fatalf("server.yml after reset = %s (%v)", data, err)
	}
}

func TestResetOutdatedManagedConfigPreservesSymlinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "external.yml")
	if err := os.WriteFile(target, []byte("server:\n  spec_version: '202612301450'\n  port: '9000'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "server.yml")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	reset, version, err := ResetOutdatedManagedConfig(dir)
	if err != nil {
		t.Fatalf("ResetOutdatedManagedConfig: %v", err)
	}
	if !reset {
		t.Fatal("reset did not rewrite the symlinked configuration target")
	}
	if version != "202612301450" {
		t.Fatalf("recorded version = %q", version)
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatalf("configuration symlink changed: target=%q err=%v", got, err)
	}
	data, err := os.ReadFile(target)
	if err != nil || strings.Contains(string(data), "spec_version") || strings.Contains(string(data), "port:") {
		t.Fatalf("symlink target was not reset: %s (%v)", data, err)
	}
}

func TestResetOutdatedManagedConfigPreservesSymlinksInDropIns(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(root, []byte("server:\n  spec_version: '202612301450'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "external.yml")
	if err := os.WriteFile(target, []byte("branding:\n  title: external\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dropIns := filepath.Join(dir, "server.d")
	if err := os.Mkdir(dropIns, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dropIns, "external.yml")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	regular := filepath.Join(dropIns, "20-old.yml")
	if err := os.WriteFile(regular, []byte("branding:\n  title: old\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if reset, _, err := ResetOutdatedManagedConfig(dir); err != nil || !reset {
		t.Fatalf("reset = %t, error = %v", reset, err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("drop-in symlink remains: %v", err)
	}
	if _, err := os.Lstat(regular); !os.IsNotExist(err) {
		t.Fatalf("regular drop-in remains: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("symlink target was removed: %v", err)
	}
}

func TestResetOutdatedManagedConfigLeavesMalformedFileUntouched(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "server.yml")
	contents := []byte("server: [broken\n")
	if err := os.WriteFile(root, contents, 0o600); err != nil {
		t.Fatal(err)
	}

	if reset, _, err := ResetOutdatedManagedConfig(dir); err == nil || reset {
		t.Fatalf("reset = %t, error = %v; malformed config must remain untouched", reset, err)
	}
	got, err := os.ReadFile(root)
	if err != nil {
		t.Fatalf("server.yml was removed: %v", err)
	}
	if string(got) != string(contents) {
		t.Fatalf("server.yml changed: %q", got)
	}
}

func TestResetOutdatedManagedConfigDoesNothingWithoutManagedFiles(t *testing.T) {
	reset, version, err := ResetOutdatedManagedConfig(t.TempDir())
	if err != nil {
		t.Fatalf("ResetOutdatedManagedConfig: %v", err)
	}
	if reset || version != "" {
		t.Fatalf("reset = %t, recorded version = %q", reset, version)
	}
}

func TestResetManagedApplicationWipesOwnedDirectoriesAndKeepsRequiredPaths(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	cacheDir := filepath.Join(root, "cache")
	logDir := filepath.Join(root, "log")
	backupDir := filepath.Join(root, "backup")
	files := map[string]string{
		filepath.Join(configDir, "server.yml"):             "server:\n  spec_version: '202612301450'\n  port: '9000'\ndb:\n  url: sqlite:///old/path.db\n",
		filepath.Join(configDir, "secrets.yml"):            "server:\n  operator_token: old-token\ndb:\n  password: db-secret\n",
		filepath.Join(configDir, "server.d", "old.yml"):    "branding:\n  title: old\n",
		filepath.Join(configDir, "ssl", "cert.pem"):        "preserved ssl\n",
		filepath.Join(configDir, "tor", "service.key"):     "preserved tor\n",
		filepath.Join(configDir, "i2p", "service.key"):     "preserved i2p\n",
		filepath.Join(configDir, "unrelated.conf"):         "removed config\n",
		filepath.Join(dataDir, "content.json"):             "removed data\n",
		filepath.Join(dataDir, "tor", "identity.key"):      "preserved data tor\n",
		filepath.Join(dataDir, "i2p", "identity.key"):      "preserved data i2p\n",
		filepath.Join(dataDir, "db", "server.db"):          "removed database\n",
		filepath.Join(cacheDir, "cache.db"):                "removed cache\n",
		filepath.Join(logDir, "server.log"):                "removed log\n",
		filepath.Join(logDir, "audit.log"):                 "preserved audit\n",
		filepath.Join(logDir, "audit.log.anchor"):          "preserved anchor\n",
		filepath.Join(logDir, "audit", "2026-12-31.jsonl"): "preserved rotated audit\n",
		filepath.Join(backupDir, "archive.tar.gz"):         "removed backup\n",
	}
	for path, contents := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	reset, err := ResetManagedApplication(configDir, "202612301450", []ResetDirectory{
		{Path: dataDir, Keep: []string{"tor", "i2p"}},
		{Path: filepath.Join(dataDir, "db")},
		{Path: cacheDir},
		{Path: logDir, Keep: []string{"audit.log", "audit.log.anchor", "audit"}},
		{Path: backupDir},
	})
	if err != nil || !reset {
		t.Fatalf("ResetManagedApplication = %t, %v", reset, err)
	}
	for path, contents := range files {
		if filepath.Base(path) == "server.yml" || filepath.Base(path) == "secrets.yml" {
			continue
		}
		keep := strings.Contains(path, string(filepath.Separator)+"ssl"+string(filepath.Separator)) ||
			strings.Contains(path, string(filepath.Separator)+"tor"+string(filepath.Separator)) ||
			strings.Contains(path, string(filepath.Separator)+"i2p"+string(filepath.Separator)) ||
			strings.Contains(path, string(filepath.Separator)+"audit")
		if keep {
			got, err := os.ReadFile(path)
			if err != nil || string(got) != contents {
				t.Errorf("preserved %s = %q, %v", path, got, err)
			}
			continue
		}
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("reset path remains %s: %v", path, err)
		}
	}
	serverData, err := os.ReadFile(filepath.Join(configDir, "server.yml"))
	if err != nil || strings.Contains(string(serverData), "spec_version") || strings.Contains(string(serverData), "port:") || !strings.Contains(string(serverData), "sqlite:///old/path.db") {
		t.Errorf("reset server configuration = %s (%v)", serverData, err)
	}
	secretData, err := os.ReadFile(filepath.Join(configDir, "secrets.yml"))
	if err != nil || strings.Contains(string(secretData), "old-token") || !strings.Contains(string(secretData), "db-secret") {
		t.Errorf("reset secrets configuration = %s (%v)", secretData, err)
	}
}

func TestResetManagedApplicationKeepsMarkerWhenDirectoryWipeFails(t *testing.T) {
	configDir := t.TempDir()
	serverPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(serverPath, []byte("server:\n  spec_version: '202612301450'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wrongType := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(wrongType, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if reset, err := ResetManagedApplication(configDir, "202612301450", []ResetDirectory{{Path: wrongType}}); err == nil || reset {
		t.Fatalf("reset = %t, error = %v; wrong path type must stop the wipe", reset, err)
	}
	serverData, err := os.ReadFile(serverPath)
	if err != nil || !strings.Contains(string(serverData), "spec_version: 0") {
		t.Fatalf("reset marker = %s (%v); interrupted wipe must keep marker 0", serverData, err)
	}
}

func TestRemoveConfigValuePreservesOtherKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.yml")
	contents := "server:\n  spec_version: '" + ResetCutoff + "'\n  port: '9000'\n"
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveConfigValue(path, "server.spec_version"); err != nil {
		t.Fatalf("RemoveConfigValue: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "spec_version") || !strings.Contains(string(data), "port: '9000'") {
		t.Fatalf("configuration after removing specification version = %q", data)
	}
}
