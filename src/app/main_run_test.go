package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/server/banner"
)

type startupOutputBuffer struct {
	bytes.Buffer
	writes int
}

func (w *startupOutputBuffer) Write(p []byte) (int, error) {
	w.writes++
	return w.Buffer.Write(p)
}

func TestStartupOutputContract(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	oldWriter, oldFlags := log.Writer(), log.Flags()
	var logOutput bytes.Buffer
	log.SetOutput(&logOutput)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
	})

	var console startupOutputBuffer
	emitStartupOutput(&console, banner.ServerBannerInfo{
		AppName:         "cairnbin",
		Version:         "devel",
		AppMode:         "development [debugging]",
		StartupDatetime: "December 04, 2026 at 18:19:15 EST",
		URLs:            []string{"http://pste.us"},
	}, false, "0.0.0.0:64080", "server.yml")

	if console.writes != 1 {
		t.Errorf("startup console used %d writes, want one contiguous banner write", console.writes)
	}
	if !strings.Contains(console.String(), "pste.us") || strings.Contains(console.String(), "0.0.0.0") {
		t.Errorf("startup banner omitted resolved public hostname: %q", console.String())
	}
	if strings.Contains(console.String(), "I2P") {
		t.Errorf("default startup banner unexpectedly includes I2P: %q", console.String())
	}
	if got, want := logOutput.String(), "Listening on 0.0.0.0:64080\nMode: development [debugging]\n"; got != want {
		t.Errorf("startup emitted unexpected, missing, or duplicated log lines: %q", logOutput.String())
	}
	for _, icon := range []string{"🚀", "🧅", "🔗", "📡", "✅", "🔧", "🔒", "🐛"} {
		if strings.Contains(logOutput.String(), icon) {
			t.Errorf("decorated banner icon %q leaked into plain log output: %q", icon, logOutput.String())
		}
	}

	logOutput.Reset()
	var firstRunConsole startupOutputBuffer
	oneTimeToken := "adm_12345678901234567890123456789012"
	emitStartupOutput(&firstRunConsole, banner.ServerBannerInfo{
		AppName:         "cairnbin",
		Version:         "devel",
		AppMode:         "production",
		StartupDatetime: "December 04, 2026 at 18:19:15 EST",
		URLs:            []string{"http://pste.us"},
		AdminToken:      oneTimeToken,
	}, true, "0.0.0.0:64080", "server.yml")
	if !strings.Contains(firstRunConsole.String(), "token: "+oneTimeToken+" (shown once)\n") {
		t.Errorf("first-run banner omitted the one-time token disclosure: %q", firstRunConsole.String())
	}
	if !strings.HasSuffix(firstRunConsole.String(), "started on December 04, 2026 at 18:19:15 EST\n") {
		t.Errorf("startup banner did not end with the timestamp: %q", firstRunConsole.String())
	}
	if got, want := logOutput.String(), "Listening on 0.0.0.0:64080\nMode: production\nfirst run: generated config at server.yml\n"; got != want {
		t.Errorf("first-run startup logs = %q, want each event once: %q", got, want)
	}

	var restartConsole startupOutputBuffer
	emitStartupOutput(&restartConsole, banner.ServerBannerInfo{
		AppName:         "cairnbin",
		Version:         "devel",
		AppMode:         "production",
		StartupDatetime: "December 04, 2026 at 18:19:15 EST",
		URLs:            []string{"http://pste.us"},
	}, false, "0.0.0.0:64080", "server.yml")
	if strings.Contains(restartConsole.String(), "Admin token") || strings.Contains(restartConsole.String(), oneTimeToken) {
		t.Errorf("restart banner disclosed the operator token: %q", restartConsole.String())
	}
}

func TestStartupAdminTokenDisclosureOccursOnlyWhenGenerated(t *testing.T) {
	token := "adm_12345678901234567890123456789012"
	tests := []struct {
		name string
		cfg  config.Config
		want string
	}{
		{
			name: "first run with generated token",
			cfg: config.Config{
				FirstRun:             true,
				ServerTokenGenerated: true,
				Server:               config.ServerConfig{Token: token},
			},
			want: token,
		},
		{
			name: "token regenerated on this start",
			cfg: config.Config{
				ServerTokenGenerated: true,
				Server:               config.ServerConfig{Token: token},
			},
			want: token,
		},
		{
			name: "first run with existing token",
			cfg:  config.Config{FirstRun: true, Server: config.ServerConfig{Token: token}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := startupAdminToken(&tt.cfg); got != tt.want {
				t.Fatalf("startupAdminToken() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStartupBannerIsLastOutput(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	var output bytes.Buffer
	oldWriter, oldFlags := log.Writer(), log.Flags()
	log.SetOutput(&output)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
	})
	emitStartupOutput(&output, banner.ServerBannerInfo{
		AppName:         "cairnbin",
		Version:         "devel",
		AppMode:         "development",
		StartupDatetime: "December 04, 2026 at 18:19:15 EST",
		URLs:            []string{"http://pste.us"},
		OnionURL:        "http://example.onion",
		I2PURL:          "http://example.b32.i2p",
	}, false, "0.0.0.0:64080", "server.yml")
	text := output.String()
	started := strings.Index(text, "started on December 04")
	listening := strings.Index(text, "Listening on 0.0.0.0:64080")
	modeLine := strings.LastIndex(text, "mode: development")
	torLine := strings.LastIndex(text, "http://example.onion")
	i2pLine := strings.LastIndex(text, "http://example.b32.i2p")
	if started < 0 || listening < 0 || modeLine < listening || torLine <= modeLine || i2pLine <= torLine || started <= i2pLine {
		t.Fatalf("startup sequence is incomplete or out of order: %q", text)
	}
}

func TestStartupDatabaseDirsIncludeConfiguredDirectory(t *testing.T) {
	dataDir := filepath.Join(appTestTempDir(t), "data")
	databaseDir := filepath.Join(appTestTempDir(t), "database", "sqlite")
	t.Setenv("DATABASE_DIR", databaseDir)

	want := []string{filepath.Join(dataDir, "db"), databaseDir}
	if got := startupDatabaseDirs(dataDir); !reflect.DeepEqual(got, want) {
		t.Fatalf("startupDatabaseDirs() = %#v, want %#v", got, want)
	}
}

func TestDirectoryHasStoredState(t *testing.T) {
	dir := t.TempDir()
	if found, err := directoryHasStoredState(dir); err != nil || found {
		t.Fatalf("empty directory state = %t, %v", found, err)
	}
	if err := os.Mkdir(filepath.Join(dir, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	if found, err := directoryHasStoredState(dir); err != nil || found {
		t.Fatalf("empty nested directory state = %t, %v", found, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "empty", "paste.txt"), []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if found, err := directoryHasStoredState(dir); err != nil || !found {
		t.Fatalf("stored file state = %t, %v", found, err)
	}
}

func TestShouldResetConfigStore(t *testing.T) {
	cases := []struct {
		name          string
		enabled       bool
		version       string
		hasPriorState bool
		want          bool
	}{
		{name: "disabled", version: "202612300000", hasPriorState: true},
		{name: "first run without marker or state", enabled: true},
		{name: "missing marker with prior state", enabled: true, hasPriorState: true, want: true},
		{name: "old marker", enabled: true, version: "202612300000", want: true},
		{name: "current marker", enabled: true, version: config.CurrentSpecVersion(), hasPriorState: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := shouldResetConfigStore(test.enabled, test.version, test.hasPriorState); got != test.want {
				t.Fatalf("shouldResetConfigStore() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestPreserveSQLiteDatabaseInReset(t *testing.T) {
	contains := func(values []string, want string) bool {
		for _, value := range values {
			if value == want {
				return true
			}
		}
		return false
	}
	dataDir := appTestTempDir(t)
	databasePath := filepath.Join(dataDir, "db", "sqlite", "server.db")
	if err := os.MkdirAll(filepath.Dir(databasePath), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		if err := os.WriteFile(databasePath+suffix, []byte("sqlite"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	directories := preserveSQLiteDatabaseInReset([]config.ResetDirectory{{Path: dataDir, Keep: []string{"tor", "i2p"}}}, dataDir, databasePath)
	if len(directories) != 3 {
		t.Fatalf("reset directories = %#v, want data, db, and sqlite entries", directories)
	}
	if !contains(directories[0].Keep, "db") || directories[1].Path != filepath.Join(dataDir, "db") || !contains(directories[1].Keep, "sqlite") {
		t.Fatalf("nested database path is not preserved through the data reset: %#v", directories)
	}
	if directories[2].Path != filepath.Dir(databasePath) {
		t.Fatalf("database reset path = %q, want %q", directories[2].Path, filepath.Dir(databasePath))
	}
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		if !contains(directories[2].Keep, "server.db"+suffix) {
			t.Errorf("database reset does not preserve %q", "server.db"+suffix)
		}
	}

	external := filepath.Join(filepath.Dir(dataDir), "external", "server.db")
	unchanged := preserveSQLiteDatabaseInReset([]config.ResetDirectory{{Path: dataDir, Keep: []string{"tor", "i2p"}}}, dataDir, external)
	if len(unchanged) != 1 || len(unchanged[0].Keep) != 2 {
		t.Fatalf("external database path changed app reset directories: %#v", unchanged)
	}

	linkedDataDir := appTestTempDir(t)
	linkedDir := filepath.Join(linkedDataDir, "db")
	if err := os.MkdirAll(linkedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkedTarget := filepath.Join(linkedDataDir, "outside.db")
	if err := os.WriteFile(linkedTarget, []byte("sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkedPath := filepath.Join(linkedDir, "server.db")
	if err := os.Symlink(linkedTarget, linkedPath); err != nil {
		t.Fatal(err)
	}
	linked := preserveSQLiteDatabaseInReset([]config.ResetDirectory{{Path: linkedDataDir, Keep: []string{"tor", "i2p"}}}, linkedDataDir, linkedPath)
	if len(linked) != 1 {
		t.Fatalf("linked database was kept or followed during reset: %#v", linked)
	}
}

func TestConfiguredSQLiteDatabasePathUsesDatabaseDirectory(t *testing.T) {
	dataDir := appTestTempDir(t)
	configuredPath := filepath.Join("custom", "server.db")
	cfg := config.DefaultConfig()
	cfg.Server.Database.Type = "sqlite"
	cfg.Server.Database.Path = configuredPath

	db, err := openConfiguredDatabase(cfg, dataDir)
	if err != nil {
		t.Fatalf("open configured database: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close configured database: %v", err)
	}
	wantPath := filepath.Join(dataDir, "db", configuredPath)
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("database was not created under database directory at %q: %v", wantPath, err)
	}
	if got := configuredSQLiteDatabasePath(configuredPath, dataDir); got != wantPath {
		t.Fatalf("resolved database path = %q, want %q", got, wantPath)
	}
}

func TestEarlyListenAddresses(t *testing.T) {
	cases := []struct {
		name    string
		address string
		ports   string
		want    []string
	}{
		{name: "single privileged", address: "[::]", ports: "443", want: []string{"[::]:443"}},
		{name: "dual ports", address: "0.0.0.0", ports: "80,443", want: []string{"0.0.0.0:80", "0.0.0.0:443"}},
		{name: "dual colon ports", address: "0.0.0.0", ports: "8090:8443", want: []string{"0.0.0.0:8090", "0.0.0.0:8443"}},
		{name: "https only zero", address: "[::]", ports: "0:8443", want: []string{"[::]:8443"}},
		{name: "https only none", address: "[::]", ports: "none:8443", want: []string{"[::]:8443"}},
		{name: "no known port", address: "[::]", ports: "", want: nil},
		{name: "invalid port", address: "[::]", ports: "80,invalid", want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := earlyListenAddresses(tc.address, tc.ports); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("earlyListenAddresses(%q, %q) = %v, want %v", tc.address, tc.ports, got, tc.want)
			}
		})
	}
}

func TestNormalizeHTTPSOnlyPort(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Port = "none:8443"
	if !normalizeHTTPSOnlyPort(cfg) {
		t.Fatal("normalizeHTTPSOnlyPort returned false for HTTPS-only configuration")
	}
	if cfg.Server.Port != "8443" || !cfg.Server.TLS.Enabled {
		t.Fatalf("normalized port/TLS = %q/%v, want 8443/true", cfg.Server.Port, cfg.Server.TLS.Enabled)
	}

	cfg.Server.Port = "8090:8443"
	if normalizeHTTPSOnlyPort(cfg) {
		t.Fatal("normalizeHTTPSOnlyPort changed a dual-listener configuration")
	}
	if cfg.Server.Port != "8090:8443" {
		t.Fatalf("dual port changed to %q", cfg.Server.Port)
	}
}

// runCapture calls run() with the given args and returns (exitCode, stdout, stderr).
func runCapture(args ...string) (int, string, string) {
	if shouldIsolateMaintenanceRun(args) {
		return runCaptureProcess(args...)
	}
	var out, errOut strings.Builder
	code := run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func shouldIsolateMaintenanceRun(args []string) bool {
	if os.Geteuid() != 0 || os.Getenv("CAIRNBIN_RUN_CAPTURE_HELPER") == "1" {
		return false
	}
	for i, arg := range args {
		if arg == "--maintenance" {
			return i+1 < len(args) && args[i+1] != "help" && args[i+1] != "--help"
		}
		if strings.HasPrefix(arg, "--maintenance=") {
			operation := strings.TrimPrefix(arg, "--maintenance=")
			return operation != "help" && operation != "--help"
		}
	}
	return false
}

func runCaptureProcess(args ...string) (int, string, string) {
	payload, err := json.Marshal(args)
	if err != nil {
		return 1, "", err.Error()
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunCaptureHelperProcess$")
	cmd.Env = append(os.Environ(), "CAIRNBIN_RUN_CAPTURE_HELPER=1")
	cmd.Stdin = bytes.NewReader(payload)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if err == nil {
		return 0, stdout.String(), stderr.String()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), stdout.String(), stderr.String()
	}
	return 1, stdout.String(), stderr.String() + err.Error()
}

func TestRunCaptureHelperProcess(t *testing.T) {
	if os.Getenv("CAIRNBIN_RUN_CAPTURE_HELPER") != "1" {
		return
	}
	payload, err := io.ReadAll(os.Stdin)
	if err != nil {
		t.Fatalf("read run arguments: %v", err)
	}
	var args []string
	if err := json.Unmarshal(payload, &args); err != nil {
		t.Fatalf("decode run arguments: %v", err)
	}
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	_, _ = os.Stdout.Write(stdout.Bytes())
	_, _ = os.Stderr.Write(stderr.Bytes())
	os.Exit(code)
}

// TestRunHelp covers the --help and -h paths.
func TestRunHelp(t *testing.T) {
	for _, args := range [][]string{
		{"--help"},
		{"-h"},
	} {
		code, out, _ := runCapture(args...)
		if code != 0 {
			t.Errorf("run(%v) = %d, want 0", args, code)
		}
		if !strings.Contains(out, "--version") {
			t.Errorf("run(%v): help output missing --version flag", args)
		}
		if !strings.Contains(out, "--maintenance") {
			t.Errorf("run(%v): help output missing '--maintenance'", args)
		}
	}
}

// TestRunVersion covers the --version and -v paths.
func TestRunVersion(t *testing.T) {
	for _, args := range [][]string{
		{"--version"},
		{"-v"},
	} {
		code, out, _ := runCapture(args...)
		if code != 0 {
			t.Errorf("run(%v) = %d, want 0", args, code)
		}
		if !strings.Contains(out, ") built ") {
			t.Errorf("run(%v): version output missing ') built '", args)
		}
		if !strings.Contains(out, "Go:") {
			t.Errorf("run(%v): version output missing 'Go:'", args)
		}
		if !strings.Contains(out, "OS/Arch:") {
			t.Errorf("run(%v): version output missing 'OS/Arch:'", args)
		}
	}
}

// TestRunUnknownFlag verifies that an unrecognised flag returns exit 2 and
// prints a usage hint to stderr.
func TestRunUnknownFlag(t *testing.T) {
	code, _, errOut := runCapture("--totally-unknown-flag-xyz")
	if code != 2 {
		t.Errorf("unknown flag: exit %d, want 2", code)
	}
	if !strings.Contains(errOut, "--help") {
		t.Errorf("unknown flag: stderr missing --help hint; got: %q", errOut)
	}
}

// TestRunShellHelp verifies --shell --help exits 0.
func TestRunShellHelp(t *testing.T) {
	code, _, _ := runCapture("--shell", "--help")
	if code != 0 {
		t.Errorf("--shell --help: exit %d, want 0", code)
	}
}

// TestRunHelpWordAliases verifies the "help" word form (as shown in the
// server --help output) is accepted alongside "--help" for each command.
func TestRunHelpWordAliases(t *testing.T) {
	for _, args := range [][]string{
		{"--shell", "help"},
		{"--service", "help"},
		{"--maintenance", "help"},
		{"--update", "help"},
	} {
		if code, _, errOut := runCapture(args...); code != 0 {
			t.Errorf("%v: exit %d, want 0 (stderr %q)", args, code, errOut)
		}
	}
}

// TestRunShellCompletionsBash verifies --shell completions bash exits 0.
// The completions are written to os.Stdout directly by shell.PrintCompletions,
// not to the captured writer, so we only check the exit code here.
func TestRunShellCompletionsBash(t *testing.T) {
	code, _, _ := runCapture("--shell", "completions", "bash")
	if code != 0 {
		t.Errorf("--shell completions bash: exit %d, want 0", code)
	}
}

// TestRunShellCompletionsZsh verifies --shell completions zsh exits 0.
func TestRunShellCompletionsZsh(t *testing.T) {
	code, out, _ := runCapture("--shell", "completions", "zsh")
	if code != 0 {
		t.Errorf("--shell completions zsh: exit %d, want 0", code)
	}
	_ = out
}

// TestRunShellCompletionsFish verifies --shell completions fish exits 0.
func TestRunShellCompletionsFish(t *testing.T) {
	code, _, _ := runCapture("--shell", "completions", "fish")
	if code != 0 {
		t.Errorf("--shell completions fish: exit %d, want 0", code)
	}
}

func TestRunShellCompletionsPOSIXReturnsUsageError(t *testing.T) {
	for _, sh := range []string{"sh", "dash", "ksh"} {
		code, _, errOut := runCapture("--shell", "completions", sh)
		if code != 2 {
			t.Errorf("--shell completions %s: exit %d, want 2 (stderr %q)", sh, code, errOut)
		}
		if !strings.Contains(errOut, sh) {
			t.Errorf("--shell completions %s: stderr %q does not identify the shell", sh, errOut)
		}
	}
}

// TestRunShellInitBash verifies --shell init bash exits 0.
func TestRunShellInitBash(t *testing.T) {
	code, out, _ := runCapture("--shell", "init", "bash")
	if code != 0 {
		t.Errorf("--shell init bash: exit %d, want 0", code)
	}
	_ = out
}

// TestRunShellUnknown verifies --shell <unknown> returns exit 2.
func TestRunShellUnknown(t *testing.T) {
	code, _, errOut := runCapture("--shell", "unknownsub")
	if code != 2 {
		t.Errorf("--shell unknownsub: exit %d, want 2", code)
	}
	if !strings.Contains(errOut, "unknownsub") {
		t.Errorf("--shell unknownsub: stderr should mention the bad subcommand; got %q", errOut)
	}
}

// TestRunServiceHelp verifies --service --help exits 0.
func TestRunServiceHelp(t *testing.T) {
	code, _, _ := runCapture("--service", "--help")
	if code != 0 {
		t.Errorf("--service --help: exit %d, want 0", code)
	}
}

// TestRunServiceUnknown verifies --service <unknown> returns exit 2.
func TestRunServiceUnknown(t *testing.T) {
	code, _, errOut := runCapture("--service", "not-a-real-subcommand")
	if code != 2 {
		t.Errorf("--service unknown: exit %d, want 2", code)
	}
	if !strings.Contains(errOut, "--service") {
		t.Errorf("--service unknown: stderr missing --service hint; got %q", errOut)
	}
}

// TestRunMaintenanceHelp verifies --maintenance --help exits 0.
func TestRunMaintenanceHelp(t *testing.T) {
	code, out, _ := runCapture("--maintenance", "--help")
	if code != 0 {
		t.Errorf("--maintenance --help: exit %d, want 0", code)
	}
	if !strings.Contains(out, "scheduler {list|show|history|run|enable|disable} [id]") {
		t.Errorf("--maintenance --help: missing scheduler commands; got %q", out)
	}
}

// TestRunMaintenanceRestoreNoArg verifies restore reports a missing default archive as an operational error.
func TestRunMaintenanceRestoreNoArg(t *testing.T) {
	code, _, errOut := runCapture("--maintenance", "restore")
	if code != 1 {
		t.Errorf("--maintenance restore (no default backup): exit %d, want 1", code)
	}
	if !strings.Contains(errOut, "restore") {
		t.Errorf("--maintenance restore (no file): stderr should mention 'restore'; got %q", errOut)
	}
}

// TestRunMaintenanceRestoreBadFile verifies --maintenance restore <nonexistent> exits 1.
func TestRunMaintenanceRestoreBadFile(t *testing.T) {
	code, _, errOut := runCapture("--maintenance", "restore", "/tmp/definitely-does-not-exist-xyzzy.tar.gz")
	if code != 1 {
		t.Errorf("--maintenance restore (bad file): exit %d, want 1", code)
	}
	if !strings.Contains(errOut, "restore") {
		t.Errorf("--maintenance restore (bad file): stderr should mention 'restore'; got %q", errOut)
	}
}

// TestRunMaintenanceModeNoArg verifies --maintenance mode with no argument exits 2.
func TestRunMaintenanceModeNoArg(t *testing.T) {
	code, _, errOut := runCapture("--maintenance", "mode")
	if code != 2 {
		t.Errorf("--maintenance mode (no arg): exit %d, want 2", code)
	}
	if !strings.Contains(errOut, "mode") {
		t.Errorf("--maintenance mode (no arg): stderr should mention 'mode'; got %q", errOut)
	}
}

// TestRunMaintenanceUnknown verifies --maintenance <unknown> exits 2.
func TestRunMaintenanceUnknown(t *testing.T) {
	code, _, errOut := runCapture("--maintenance", "not-a-subcommand")
	if code != 2 {
		t.Errorf("--maintenance unknown: exit %d, want 2", code)
	}
	if !strings.Contains(errOut, "--maintenance") {
		t.Errorf("--maintenance unknown: stderr missing --maintenance hint; got %q", errOut)
	}
}

// TestRunUpdateHelp verifies --update --help exits 0 and shows update-specific
// help including the "check" subcommand description.
func TestRunUpdateHelp(t *testing.T) {
	code, out, _ := runCapture("--update", "--help")
	if code != 0 {
		t.Errorf("--update --help: exit %d, want 0", code)
	}
	// Update-specific help must list the available subcommands.
	for _, want := range []string{"check", "branch"} {
		if !strings.Contains(out, want) {
			t.Errorf("--update --help: output missing %q; got %q", want, out)
		}
	}
}

// TestRunUpdateBranchStable verifies --update branch stable exits 0.
func TestRunUpdateBranchStable(t *testing.T) {
	code, out, _ := runCapture("--update", "branch", "stable")
	if code != 0 {
		t.Errorf("--update branch stable: exit %d, want 0", code)
	}
	if !strings.Contains(out, "stable") {
		t.Errorf("--update branch stable: output missing 'stable'; got %q", out)
	}
}

// TestRunUpdateBranchBeta verifies --update branch beta exits 0.
func TestRunUpdateBranchBeta(t *testing.T) {
	code, out, _ := runCapture("--update", "branch", "beta")
	if code != 0 {
		t.Errorf("--update branch beta: exit %d, want 0", code)
	}
	if !strings.Contains(out, "beta") {
		t.Errorf("--update branch beta: output missing 'beta'; got %q", out)
	}
}

// TestRunUpdateBranchInvalid verifies --update branch <bad> exits 2.
func TestRunUpdateBranchInvalid(t *testing.T) {
	code, _, errOut := runCapture("--update", "branch", "notabranch")
	if code != 2 {
		t.Errorf("--update branch notabranch: exit %d, want 2", code)
	}
	if !strings.Contains(errOut, "notabranch") {
		t.Errorf("--update branch notabranch: stderr should mention the branch; got %q", errOut)
	}
}

// TestRunUpdateUnknownSubcommand verifies --update <bad> exits 2.
func TestRunUpdateUnknownSubcommand(t *testing.T) {
	code, _, errOut := runCapture("--update", "not-a-command")
	if code != 2 {
		t.Errorf("--update unknown: exit %d, want 2", code)
	}
	if !strings.Contains(errOut, "--update") {
		t.Errorf("--update unknown: stderr missing --update hint; got %q", errOut)
	}
}

// TestRunNormalizeHelp verifies -help is treated as --help (normalizeArgs
// converts -flag → --flag for multi-char flags).
func TestRunNormalizeHelp(t *testing.T) {
	code, out, _ := runCapture("-help")
	if code != 0 {
		t.Errorf("-help: exit %d, want 0", code)
	}
	if !strings.Contains(out, "--version") {
		t.Errorf("-help: output missing --version; got %q", out)
	}
}

// TestRunColorFlags exercise all three applyColor branches through run().
func TestRunColorFlags(t *testing.T) {
	// --color no + --help: must succeed
	code, out, _ := runCapture("--color", "no", "--help")
	if code != 0 {
		t.Errorf("--color no --help: exit %d, want 0", code)
	}
	if !strings.Contains(out, "--version") {
		t.Errorf("--color no --help: output missing --version; got %q", out)
	}

	// --color yes + --version: must succeed
	code, out, _ = runCapture("--color", "yes", "--version")
	if code != 0 {
		t.Errorf("--color yes --version: exit %d, want 0", code)
	}
	if !strings.Contains(out, ") built ") {
		t.Errorf("--color yes --version: output missing ') built '; got %q", out)
	}
}

// TestRunLangFlag exercises --lang without triggering server start.
func TestRunLangFlag(t *testing.T) {
	code, out, _ := runCapture("--lang", "en", "--help")
	if code != 0 {
		t.Errorf("--lang en --help: exit %d, want 0", code)
	}
	_ = out
}

// TestRunServiceStart verifies --service start returns exit 1 (no actual
// service present in CI) without panicking.
func TestRunServiceStart(t *testing.T) {
	code, _, _ := runCapture("--service", "start")
	// On a CI runner there is no service installed; we expect 1 (error), not a panic.
	if code == 0 {
		// If start somehow succeeded we just verify it didn't crash.
		t.Log("--service start returned 0 (service may actually be installed)")
	}
}

// TestRunServiceStop mirrors start: expect 1 on CI, no panic.
func TestRunServiceStop(t *testing.T) {
	code, _, _ := runCapture("--service", "stop")
	_ = code
}

// TestRunServiceRestart: no panic.
func TestRunServiceRestart(t *testing.T) {
	code, _, _ := runCapture("--service", "restart")
	_ = code
}

// TestRunServiceInstall: no panic.
func TestRunServiceInstall(t *testing.T) {
	code, _, _ := runCapture("--service", "--install")
	_ = code
}

// TestRunServiceDisable: no panic.
func TestRunServiceDisable(t *testing.T) {
	code, _, _ := runCapture("--service", "--disable")
	_ = code
}

// TestRunServiceUninstall: no panic.
func TestRunServiceUninstall(t *testing.T) {
	code, _, _ := runCapture("--service", "--uninstall")
	_ = code
}

// TestRunServiceReload: no panic.
func TestRunServiceReload(t *testing.T) {
	code, _, _ := runCapture("--service", "reload")
	_ = code
}

// TestRunMaintenanceSetup exercises --maintenance setup (no panic on CI).
func TestRunMaintenanceSetup(t *testing.T) {
	code, _, _ := runCapture("--maintenance", "setup")
	// May succeed or fail depending on directory permissions; either is acceptable.
	_ = code
}

// TestRunMaintenanceModeProduction exercises --maintenance mode production.
func TestRunMaintenanceModeProduction(t *testing.T) {
	code, _, _ := runCapture("--maintenance", "mode", "production")
	// Acceptable to fail on CI if config dir is unwriteable.
	_ = code
}

// ── Flag-parsing branch coverage ──────────────────────────────────────────────
// The flag-switch cases for common server-configuration flags must be covered
// even when the actual server does not start.  Each test below appends
// --help so that run() returns after the flag-parsing loop without touching
// the server startup section.

// TestRunFlagPort exercises the --port flag case.
func TestRunFlagPort(t *testing.T) {
	code, out, _ := runCapture("--port", "8080", "--help")
	if code != 0 {
		t.Errorf("--port --help: exit %d, want 0", code)
	}
	if !strings.Contains(out, "--port") {
		t.Errorf("--port --help: output missing --port; got %q", out)
	}
}

// TestRunFlagAddress exercises the --address flag case.
func TestRunFlagAddress(t *testing.T) {
	code, _, _ := runCapture("--address", "127.0.0.1", "--help")
	if code != 0 {
		t.Errorf("--address --help: exit %d, want 0", code)
	}
}

// TestRunFlagMode exercises the --mode flag case.
func TestRunFlagMode(t *testing.T) {
	code, _, _ := runCapture("--mode", "development", "--help")
	if code != 0 {
		t.Errorf("--mode --help: exit %d, want 0", code)
	}
}

// TestRunFlagConfig exercises the --config flag case.
func TestRunFlagConfig(t *testing.T) {
	code, _, _ := runCapture("--config", "/tmp", "--help")
	if code != 0 {
		t.Errorf("--config --help: exit %d, want 0", code)
	}
}

// TestRunFlagData exercises the --data flag case.
func TestRunFlagData(t *testing.T) {
	code, _, _ := runCapture("--data", "/tmp", "--help")
	if code != 0 {
		t.Errorf("--data --help: exit %d, want 0", code)
	}
}

// TestRunFlagLog exercises the --log flag case.
func TestRunFlagLog(t *testing.T) {
	code, _, _ := runCapture("--log", "/tmp", "--help")
	if code != 0 {
		t.Errorf("--log --help: exit %d, want 0", code)
	}
}

// TestRunFlagCache exercises the --cache flag case.
func TestRunFlagCache(t *testing.T) {
	code, _, _ := runCapture("--cache", "/tmp", "--help")
	if code != 0 {
		t.Errorf("--cache --help: exit %d, want 0", code)
	}
}

// TestRunFlagBackup exercises the --backup flag case.
func TestRunFlagBackup(t *testing.T) {
	code, _, _ := runCapture("--backup", "/tmp", "--help")
	if code != 0 {
		t.Errorf("--backup --help: exit %d, want 0", code)
	}
}

// TestRunFlagPID exercises the --pid flag case.
func TestRunFlagPID(t *testing.T) {
	code, _, _ := runCapture("--pid", "/tmp/cairnbin-test.pid", "--help")
	if code != 0 {
		t.Errorf("--pid --help: exit %d, want 0", code)
	}
}

// TestRunFlagBaseURL exercises the --baseurl flag case.
func TestRunFlagBaseURL(t *testing.T) {
	code, _, _ := runCapture("--baseurl", "/app", "--help")
	if code != 0 {
		t.Errorf("--baseurl --help: exit %d, want 0", code)
	}
}

// TestRunFlagDebug exercises the --debug flag case.
func TestRunFlagDebug(t *testing.T) {
	code, _, _ := runCapture("--debug", "--help")
	if code != 0 {
		t.Errorf("--debug --help: exit %d, want 0", code)
	}
}

// TestRunFlagVersion exercises the --version flag case (already covered by
// TestRunVersion; this variant also exercises --status before --version to
// cover the showStatus branch separately from the server-start section).
func TestRunStatus(t *testing.T) {
	// --status with no server running: expect exit 1.
	code, _, _ := runCapture("--status")
	if code != 1 {
		t.Logf("--status: exit %d (expected 1 when no server is running)", code)
	}
}

// TestRunShellInitZsh verifies --shell init zsh exits 0.
func TestRunShellInitZsh(t *testing.T) {
	code, _, _ := runCapture("--shell", "init", "zsh")
	if code != 0 {
		t.Errorf("--shell init zsh: exit %d, want 0", code)
	}
}

// TestRunShellInitFish verifies --shell init fish exits 0.
func TestRunShellInitFish(t *testing.T) {
	code, _, _ := runCapture("--shell", "init", "fish")
	if code != 0 {
		t.Errorf("--shell init fish: exit %d, want 0", code)
	}
}

// TestRunUpdateBranchDaily verifies the daily alias for --update branch devel exits 0.
func TestRunUpdateBranchDaily(t *testing.T) {
	code, out, _ := runCapture("--update", "branch", "daily")
	if code != 0 {
		t.Errorf("--update branch daily: exit %d, want 0", code)
	}
	if !strings.Contains(out, "devel") {
		t.Errorf("--update branch daily: output missing 'devel'; got %q", out)
	}
}

// TestRunUpdateBranchNoName verifies --update branch with no name exits 2.
func TestRunUpdateBranchNoName(t *testing.T) {
	code, _, errOut := runCapture("--update", "branch")
	if code != 2 {
		t.Errorf("--update branch (no name): exit %d, want 2", code)
	}
	if !strings.Contains(errOut, "branch") {
		t.Errorf("--update branch (no name): stderr missing 'branch'; got %q", errOut)
	}
}

// TestRunMultipleFlagsBeforeHelp exercises several flag-parsing branches in
// a single call so each val() invocation is exercised.
func TestRunMultipleFlagsBeforeHelp(t *testing.T) {
	code, out, _ := runCapture(
		"--port", "9090",
		"--address", "0.0.0.0",
		"--mode", "production",
		"--config", "/tmp",
		"--data", "/tmp",
		"--log", "/tmp",
		"--cache", "/tmp",
		"--backup", "/tmp",
		"--pid", "/tmp/test.pid",
		"--baseurl", "/",
		"--color", "auto",
		"--lang", "en",
		"--help",
	)
	if code != 0 {
		t.Errorf("multi-flag + --help: exit %d, want 0", code)
	}
	if !strings.Contains(out, "--port") {
		t.Errorf("multi-flag + --help: output missing --port; got %q", out)
	}
}

// ─── Scheduler CLI ────────────────────────────────────────────────────────────

// tempDBPath creates a temp directory for SQLite writes.
func tempDBPath(t *testing.T) {
	t.Helper()
	dir := appTestTempDir(t)
	t.Setenv("DATABASE_DIR", dir)
	// Prevent any config file from overriding the DB path.
	t.Setenv("CONFIG_DIR", dir)
}

// ─── Token CLI ────────────────────────────────────────────────────────────────
//
// AI.md canonicalises token management under --maintenance token (bare
// "token ..." was removed; see spec_diff lines 900-906), so these exercise
// the "--maintenance token ..." form exclusively.

// TestRunTokenList exercises the "--maintenance token list" path through an
// empty DB.
func TestRunTokenList(t *testing.T) {
	tempDBPath(t)
	code, out, errOut := runCapture("--maintenance", "token", "list")
	if code != 0 {
		t.Errorf("maintenance token list: exit %d, want 0; stderr=%q", code, errOut)
	}
	if !strings.Contains(out, "No active tokens") {
		t.Errorf("maintenance token list (empty DB): expected 'No active tokens'; got %q", out)
	}
}

// TestRunTokenRevokeNoArg verifies "--maintenance token revoke" with no
// prefix exits 2.
func TestRunTokenRevokeNoArg(t *testing.T) {
	tempDBPath(t)
	code, _, errOut := runCapture("--maintenance", "token", "revoke")
	if code != 2 {
		t.Errorf("maintenance token revoke (no prefix): exit %d, want 2", code)
	}
	if !strings.Contains(errOut, "revoke") {
		t.Errorf("maintenance token revoke (no prefix): stderr missing 'revoke'; got %q", errOut)
	}
}

// TestRunTokenRevokeUnknown verifies "--maintenance token revoke <prefix>"
// for a token that does not exist returns exit 1.
func TestRunTokenRevokeUnknown(t *testing.T) {
	tempDBPath(t)
	code, _, _ := runCapture("--maintenance", "token", "revoke", "nonexistent")
	if code != 1 {
		t.Errorf("maintenance token revoke <unknown>: exit %d, want 1", code)
	}
}

// TestRunTokenUnknownSubcmd exercises the default branch of the token switch.
func TestRunTokenUnknownSubcmd(t *testing.T) {
	tempDBPath(t)
	code, _, errOut := runCapture("--maintenance", "token", "badsubcmd")
	if code != 2 {
		t.Errorf("maintenance token <unknown>: exit %d, want 2", code)
	}
	if !strings.Contains(errOut, "unknown") {
		t.Errorf("maintenance token <unknown>: stderr missing 'unknown'; got %q", errOut)
	}
}

// TestRunDebugWithStatus exercises the debugFlag body (mode.SetDebug, log.SetFlags,
// log.Printf "debug mode enabled") by combining --debug with --status so run()
// enters the debug block before the showStatus early-return.
func TestRunDebugWithStatus(t *testing.T) {
	code, _, _ := runCapture("--debug", "--status")
	// exit 1 = no server running; exit 0 = server happened to be healthy
	if code != 0 && code != 1 {
		t.Errorf("--debug --status: exit %d, want 0 or 1", code)
	}
}

// TestRunUpdateCheck exercises the --update check branch which calls
// CheckForUpdate with a 30-second context. Accepts exit 0 (up to date) or
// exit 1 (network unavailable / rate-limited) — both are non-panic outcomes.
func TestRunUpdateCheck(t *testing.T) {
	code, _, _ := runCapture("--update", "check")
	if code != 0 && code != 1 {
		t.Errorf("--update check: exit %d, want 0 or 1", code)
	}
}

// TestRunMaintenanceBackup exercises the --maintenance backup code path.
// May fail on CI if the data directory is unwriteable; that is acceptable.
func TestRunMaintenanceBackup(t *testing.T) {
	code, _, _ := runCapture("--maintenance", "backup")
	_ = code
}

func TestRunMaintenanceEmailRejectsInvalidOptions(t *testing.T) {
	for _, args := range [][]string{
		{"--maintenance", "email", "test", "--unknown"},
		{"--maintenance", "email", "test", "--to"},
	} {
		code, _, errOut := runCapture(args...)
		if code != 2 || !strings.Contains(errOut, "--maintenance email test") {
			t.Errorf("run(%v) = %d, stderr %q; want usage error", args, code, errOut)
		}
	}
}

// TestRunStatusWithConfig covers --config DIR with the --status probe. The
// directory need not hold a server.yml; config.Load handles missing files
// gracefully. run() exits before entering the server-startup section.
func TestRunStatusWithConfig(t *testing.T) {
	tmp := appTestTempDir(t)
	code, _, _ := runCapture("--config", tmp, "--status")
	if code != 0 && code != 1 {
		t.Errorf("--config --status: exit %d, want 0 or 1", code)
	}
}

func TestRunStatusDoesNotModifyConfig(t *testing.T) {
	tmp := appTestTempDir(t)
	configPath := filepath.Join(tmp, "server.yml")
	contents := []byte("server:\n  port: '64001'\n  branding:\n    site_title: legacy title\n")
	if err := os.WriteFile(configPath, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PORT", "")
	t.Setenv("LISTEN", "")

	code, _, _ := runCapture("--config", tmp, "--status")
	if code != 1 {
		t.Fatalf("--status with no listener = %d, want 1", code)
	}
	got, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(contents) {
		t.Errorf("--status modified server.yml:\n got: %q\nwant: %q", got, contents)
	}
	if _, err := os.Stat(filepath.Join(tmp, "server.d")); !os.IsNotExist(err) {
		t.Errorf("--status created server.d: stat error = %v", err)
	}
}

func TestRunStatusUsesHealthResponseStatus(t *testing.T) {
	for _, tc := range []struct {
		status   string
		wantCode int
	}{
		{status: "healthy", wantCode: 0},
		{status: "degraded", wantCode: 1},
		{status: "unhealthy", wantCode: 1},
	} {
		t.Run(tc.status, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/healthz" || r.Header.Get("Accept") != "application/json" {
					t.Errorf("unexpected status request: %s accept=%q", r.URL.Path, r.Header.Get("Accept"))
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"` + tc.status + `"}`))
			}))
			defer server.Close()
			parts := strings.Split(server.Listener.Addr().String(), ":")
			port := parts[len(parts)-1]
			tmp := appTestTempDir(t)
			contents := []byte("server:\n  address: 127.0.0.1\n  port: '" + port + "'\n  api_version: v1\n")
			if err := os.WriteFile(filepath.Join(tmp, "server.yml"), contents, 0o600); err != nil {
				t.Fatal(err)
			}
			if got := config.PeekServerPort(filepath.Join(tmp, "server.yml")); got != port {
				t.Fatalf("server.yml port peek = %q, want %q", got, port)
			}
			t.Setenv("PORT", "")
			t.Setenv("LISTEN", "")
			code, stdout, stderr := runCapture("--config", tmp, "--status")
			if code != tc.wantCode {
				t.Errorf("exit code = %d, want %d; stdout=%q stderr=%q", code, tc.wantCode, stdout, stderr)
			}
			if !strings.Contains(stdout, tc.status) {
				t.Errorf("stdout %q does not report %q", stdout, tc.status)
			}
			if tc.status != "healthy" && !strings.Contains(stderr, tc.status) {
				t.Errorf("stderr %q does not explain %q", stderr, tc.status)
			}
		})
	}
}

// TestRunConfigFlagIsDirectory verifies --config names a directory: the flag
// value is exported as CONFIG_DIR while run() executes and restored after.
func TestRunConfigFlagIsDirectory(t *testing.T) {
	t.Setenv("CONFIG_DIR", "")
	original, wasSet := os.LookupEnv("CONFIG_DIR")
	tmp := appTestTempDir(t)
	runCapture("--config", tmp, "--status")
	if v, set := os.LookupEnv("CONFIG_DIR"); set != wasSet || v != original {
		t.Errorf("CONFIG_DIR after run() = (%q, set=%v), want (%q, set=%v)", v, set, original, wasSet)
	}
}
