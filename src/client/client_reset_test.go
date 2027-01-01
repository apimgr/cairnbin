package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	clientpaths "github.com/apimgr/cairnbin/src/client/paths"
	"github.com/apimgr/cairnbin/src/config"
)

func setupClientResetPaths(t *testing.T) (string, string, string, string) {
	t.Helper()
	root := t.TempDir()
	configHome := filepath.Join(root, "config")
	dataHome := filepath.Join(root, "data")
	cacheHome := filepath.Join(root, "cache")
	home := filepath.Join(root, "home")
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("XDG_DATA_HOME", dataHome)
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	t.Setenv("HOME", home)
	clientpaths.ActiveConfigPath = ""
	t.Cleanup(func() { clientpaths.ActiveConfigPath = "" })
	return clientpaths.ConfigFile(), clientpaths.DataDir(), clientpaths.CacheDir(), clientpaths.LogDir()
}

func writeResetTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func requireClientSpecVersion(t *testing.T, path, want string) {
	t.Helper()
	version, exists, err := readClientSpecVersion(path)
	if err != nil || !exists || version != want {
		t.Fatalf("client spec version = %q, exists=%t, err=%v; want %q", version, exists, err, want)
	}
}

func TestPrepareClientStateFirstRunRecordsCurrentSpec(t *testing.T) {
	configPath, _, _, _ := setupClientResetPaths(t)
	if err := prepareClientState(configPath); err != nil {
		t.Fatalf("prepareClientState: %v", err)
	}
	requireClientSpecVersion(t, configPath, config.CurrentSpecVersion())
}

func TestPrepareClientStatePreservesHandWrittenFirstRunConfig(t *testing.T) {
	configPath, _, _, _ := setupClientResetPaths(t)
	writeResetTestFile(t, configPath, "server:\n  primary: https://configured.example\n")
	if err := prepareClientState(configPath); err != nil {
		t.Fatalf("prepareClientState: %v", err)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !strings.Contains(string(data), "https://configured.example") {
		t.Fatalf("first-run config was not preserved and versioned: %s", data)
	}
	requireClientSpecVersion(t, configPath, config.CurrentSpecVersion())
}

func TestPrepareClientStatePreservesCurrentConfigOnEveryStart(t *testing.T) {
	configPath, _, _, _ := setupClientResetPaths(t)
	want := "server:\n  primary: https://configured.example\napp:\n  spec_version: " + config.CurrentSpecVersion() + "\n"
	writeResetTestFile(t, configPath, want)
	if err := prepareClientState(configPath); err != nil {
		t.Fatalf("prepareClientState: %v", err)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !strings.Contains(string(data), "https://configured.example") {
		t.Fatalf("current config was overwritten: %s", data)
	}
}

func TestPrepareClientStateRejectsMalformedConfig(t *testing.T) {
	configPath, _, _, _ := setupClientResetPaths(t)
	const malformed = "server: [\n"
	writeResetTestFile(t, configPath, malformed)
	if err := prepareClientState(configPath); err == nil {
		t.Fatal("prepareClientState accepted malformed config")
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if string(data) != malformed {
		t.Fatalf("malformed config was rewritten: %q", data)
	}
}

func TestPrepareClientStateResetsLinkedConfigDirectoryWithoutReplacingLink(t *testing.T) {
	configPath, _, _, _ := setupClientResetPaths(t)
	configRoot := filepath.Dir(configPath)
	linkedTarget := filepath.Join(t.TempDir(), "app-config")
	if err := os.MkdirAll(linkedTarget, 0o700); err != nil {
		t.Fatal(err)
	}
	writeResetTestFile(t, filepath.Join(linkedTarget, "cli.yml"), "server:\n  primary: https://old.example\napp:\n  spec_version: 202001010000\n")
	writeResetTestFile(t, filepath.Join(linkedTarget, "profile.yml"), "old profile\n")
	if err := os.MkdirAll(filepath.Dir(configRoot), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(linkedTarget, configRoot); err != nil {
		t.Fatal(err)
	}
	if err := prepareClientState(configPath); err != nil {
		t.Fatalf("prepareClientState: %v", err)
	}
	info, err := os.Lstat(configRoot)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("config directory link was not retained: info=%v err=%v", info, err)
	}
	if _, err := os.Lstat(filepath.Join(linkedTarget, "profile.yml")); !os.IsNotExist(err) {
		t.Fatalf("stale profile remains: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(linkedTarget, "cli.yml"))
	if err != nil {
		t.Fatalf("read reset config: %v", err)
	}
	if strings.Contains(string(data), "old.example") {
		t.Fatalf("linked config was not reset: %s", data)
	}
	requireClientSpecVersion(t, filepath.Join(linkedTarget, "cli.yml"), config.CurrentSpecVersion())
}

func TestPrepareClientStateStaleResetRemovesOwnedStateAndKeepsAllowedPaths(t *testing.T) {
	configPath, dataDir, cacheDir, logDir := setupClientResetPaths(t)
	configRoot := filepath.Dir(configPath)
	writeResetTestFile(t, configPath, "server:\n  primary: https://old.example\napp:\n  spec_version: 202001010000\n")
	writeResetTestFile(t, filepath.Join(configRoot, "profile.yml"), "profile: old\n")
	writeResetTestFile(t, filepath.Join(configRoot, "ssl", "client.pem"), "kept")
	writeResetTestFile(t, filepath.Join(configRoot, "tor", "torrc"), "kept")
	writeResetTestFile(t, filepath.Join(dataDir, "private", "token"), "removed")
	writeResetTestFile(t, filepath.Join(dataDir, "tor", "state"), "kept")
	writeResetTestFile(t, filepath.Join(cacheDir, "response.json"), "removed")
	writeResetTestFile(t, filepath.Join(logDir, "cli.log"), "removed")
	writeResetTestFile(t, filepath.Join(logDir, "audit.log"), "kept")
	if err := prepareClientState(configPath); err != nil {
		t.Fatalf("prepareClientState: %v", err)
	}
	for _, removed := range []string{filepath.Join(configRoot, "profile.yml"), filepath.Join(dataDir, "private"), filepath.Join(cacheDir, "response.json"), filepath.Join(logDir, "cli.log")} {
		if _, err := os.Lstat(removed); !os.IsNotExist(err) {
			t.Errorf("stale state remains at %s (err %v)", removed, err)
		}
	}
	for _, kept := range []string{filepath.Join(configRoot, "ssl", "client.pem"), filepath.Join(configRoot, "tor", "torrc"), filepath.Join(dataDir, "tor", "state"), filepath.Join(logDir, "audit.log")} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("preserved state missing at %s: %v", kept, err)
		}
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config record: %v", err)
	}
	if strings.Contains(string(data), "old.example") {
		t.Fatalf("reset config contains unexpected state: %s", data)
	}
	requireClientSpecVersion(t, configPath, config.CurrentSpecVersion())
}

func TestClientCommandSkipsResetForEarlyCommands(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"-v"}, {"--version"}, {"--shell", "completions", "bash"}, {"create", "--help"}, {"help", "create"}} {
		if !clientCommandSkipsReset(args) {
			t.Errorf("clientCommandSkipsReset(%q) = false", args)
		}
	}
	if clientCommandSkipsReset([]string{"create", "file.txt"}) {
		t.Fatal("ordinary work command incorrectly skips reset")
	}
	if clientCommandSkipsReset([]string{"create", "file.txt", "help"}) {
		t.Fatal("ordinary positional argument incorrectly skips reset")
	}
	if clientCommandSkipsReset([]string{"--token", "--help", "create"}) {
		t.Fatal("flag value incorrectly skips reset")
	}
}
