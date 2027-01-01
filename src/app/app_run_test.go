package app

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/svcmgr"
)

func TestStartupCreatesServiceAccountBeforeDirectories(t *testing.T) {
	_, testFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("could not locate startup test source")
	}
	source, err := os.ReadFile(filepath.Join(filepath.Dir(testFile), "app.go"))
	if err != nil {
		t.Fatalf("read startup implementation: %v", err)
	}
	text := string(source)
	phaseStart := strings.Index(text, "var startupUpdateFailure error")
	databaseStep := strings.Index(text, "databaseDirs := startupDatabaseDirs(dataDir)")
	if phaseStart < 0 || databaseStep < 0 || databaseStep <= phaseStart {
		t.Fatal("could not locate ordered startup phase")
	}
	startupPhase := text[phaseStart:databaseStep]
	if !strings.Contains(startupPhase, `svcmgr.EnsureServiceAccount("")`) {
		t.Fatalf("startup must prepare the service account before creating runtime directories")
	}
}

func TestStartupResetsConfigurationOnlyAfterDatabaseReset(t *testing.T) {
	_, testFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("could not locate startup test source")
	}
	source, err := os.ReadFile(filepath.Join(filepath.Dir(testFile), "app.go"))
	if err != nil {
		t.Fatalf("read startup implementation: %v", err)
	}
	text := string(source)
	readMarker := strings.Index(text, "database.ReadSQLiteSpecVersion(databasePath)")
	databaseOpen := strings.Index(text, "database.NewDatabaseWithCacheAndTLSAndReset(")
	configReset := strings.Index(text, "config.ResetManagedApplication(configDir, resetVersion, resetDirectories)")
	if readMarker < 0 || databaseOpen <= readMarker || configReset <= databaseOpen {
		t.Fatal("configuration reset must follow the completed database reset")
	}
	if strings.Contains(text[readMarker:databaseOpen], "config.ResetManagedConfig(") || strings.Contains(text[readMarker:databaseOpen], "config.ResetOutdatedManagedConfig(") {
		t.Fatal("configuration reset must not run before the database reset succeeds")
	}
}

func TestPrivatePathsAreEnforcedBeforeReadingConfig(t *testing.T) {
	_, testFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("could not locate startup test source")
	}
	source, err := os.ReadFile(filepath.Join(filepath.Dir(testFile), "app.go"))
	if err != nil {
		t.Fatalf("read startup implementation: %v", err)
	}
	text := string(source)
	runStart := strings.Index(text, "func runWithConfigWithError(")
	privateCheck := strings.Index(text, "if err := enforcePrivateStartupPaths(earlyConfigDir")
	firstConfigRead := strings.Index(text, "config.ReadLanguage(filepath.Join(earlyConfigDir")
	if runStart < 0 || privateCheck < runStart || firstConfigRead <= privateCheck {
		t.Fatal("private paths must be enforced before the first server.yml read")
	}
	if !strings.Contains(text, `filepath.Join(configDir, "secrets.yml")`) {
		t.Fatal("secrets.yml must be included in startup private-path enforcement")
	}
}

func appTestTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	parent := filepath.Dir(dir)
	info, err := os.Stat(parent)
	if err != nil {
		t.Fatalf("stat test temp parent: %v", err)
	}
	mode := info.Mode().Perm()
	if err := os.Chmod(parent, mode|0o011); err != nil {
		t.Fatalf("allow the service identity to traverse test temp parent: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, mode) })
	return dir
}

func TestMain(m *testing.M) {
	if os.Getenv("CAIRNBIN_APP_RUN_HELPER") == "1" || os.Getenv("CAIRNBIN_RUN_CAPTURE_HELPER") == "1" {
		os.Exit(m.Run())
	}
	tempRoot := projectScopedTempRootAt("/tmp")
	runBase := filepath.Join(tempRoot, "runs")
	if err := os.MkdirAll(runBase, 0o700); err != nil {
		os.Exit(1)
	}
	projectTempModes := map[string]os.FileMode{}
	for _, dir := range []string{filepath.Dir(tempRoot), tempRoot, runBase} {
		info, err := os.Stat(dir)
		if err == nil {
			projectTempModes[dir] = info.Mode().Perm()
		}
	}
	for _, dir := range []string{filepath.Dir(tempRoot), tempRoot, runBase} {
		info, err := os.Stat(dir)
		if err == nil {
			mode := info.Mode().Perm() | 0o011
			if err := os.Chmod(dir, mode); err != nil {
				os.Exit(1)
			}
		}
	}
	testTempRoot, err := os.MkdirTemp(runBase, "app-tests-")
	if err != nil {
		os.Exit(1)
	}
	if err := os.Chmod(testTempRoot, 0o711); err != nil {
		_ = os.RemoveAll(testTempRoot)
		os.Exit(1)
	}
	previousTempDir, hadTempDir := os.LookupEnv("TMPDIR")
	if err := os.Setenv("TMPDIR", testTempRoot); err != nil {
		_ = os.RemoveAll(testTempRoot)
		os.Exit(1)
	}
	code := m.Run()
	if hadTempDir {
		_ = os.Setenv("TMPDIR", previousTempDir)
	} else {
		_ = os.Unsetenv("TMPDIR")
	}
	_ = os.RemoveAll(testTempRoot)
	for dir, mode := range projectTempModes {
		_ = os.Chmod(dir, mode)
	}
	os.Exit(code)
}

func TestRunStartsServesAndShutsDown(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the integration test exercises the Linux service-user privilege drop")
	}
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve test port: %v", err)
	}
	port := reserved.Addr().(*net.TCPAddr).Port
	if err := reserved.Close(); err != nil {
		t.Fatalf("release test port: %v", err)
	}

	root := appTestTempDir(t)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatalf("allow the service identity to traverse the test root: %v", err)
	}
	if err := svcmgr.EnsureServiceAccount(""); err != nil {
		t.Fatalf("ensure service account for privilege-drop test: %v", err)
	}
	serviceUser, err := user.Lookup("cairnbin")
	if err != nil {
		t.Fatalf("look up service user: %v", err)
	}
	serviceUID, err := strconv.Atoi(serviceUser.Uid)
	if err != nil {
		t.Fatalf("parse service user ID: %v", err)
	}
	serviceGID, err := strconv.Atoi(serviceUser.Gid)
	if err != nil {
		t.Fatalf("parse service group ID: %v", err)
	}
	if err := os.Chown(root, serviceUID, serviceGID); err != nil {
		t.Fatalf("assign test root to service user: %v", err)
	}
	writeAppGeoIPFixtures(t, root, serviceUID, serviceGID)
	smtpPort := startAppSMTPFixture(t)
	configDir := filepath.Join(root, "config")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatalf("create test config directory: %v", err)
	}
	if err := os.Chown(configDir, serviceUID, serviceGID); err != nil {
		t.Fatalf("assign config directory to service user: %v", err)
	}
	childProjectTempDir := filepath.Join(root, "project-tmp")
	if err := os.MkdirAll(childProjectTempDir, 0o700); err != nil {
		t.Fatalf("create child project temp directory: %v", err)
	}
	if err := os.Chown(childProjectTempDir, serviceUID, serviceGID); err != nil {
		t.Fatalf("assign child project temp directory to service user: %v", err)
	}
	serverConfig := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(serverConfig, []byte("server:\n  spec_version: '"+config.CurrentSpecVersion()+"'\n  address: 127.0.0.1\n  port: \""+strconv.Itoa(port)+"\"\nnotify:\n  email:\n    smtp_host: 127.0.0.1\n    smtp_port: "+strconv.Itoa(smtpPort)+"\n"), 0o600); err != nil {
		t.Fatalf("write test server config: %v", err)
	}
	if err := os.Chown(serverConfig, serviceUID, serviceGID); err != nil {
		t.Fatalf("assign server config to service user: %v", err)
	}
	secretsFile := filepath.Join(configDir, "secrets.yml")
	if err := os.WriteFile(secretsFile, nil, 0o644); err != nil {
		t.Fatalf("write test secrets file: %v", err)
	}
	if err := os.Chown(secretsFile, serviceUID, serviceGID); err != nil {
		t.Fatalf("assign secrets file to service user: %v", err)
	}

	args := []string{
		"--address", "127.0.0.1", "--port", strconv.Itoa(port),
		"--config", configDir,
		"--data", filepath.Join(root, "data"),
		"--cache", filepath.Join(root, "cache"),
		"--log", filepath.Join(root, "log"),
		"--backup", filepath.Join(root, "backup"),
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunAppHelperProcess$")
	cmd.Dir = root
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("open app helper control pipe: %v", err)
	}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	childEnv := make([]string, 0, len(os.Environ())+4)
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "TMPDIR=") && !strings.HasPrefix(item, "PROJECT_TMP_DIR=") {
			childEnv = append(childEnv, item)
		}
	}
	cmd.Env = append(childEnv, "TMPDIR="+childProjectTempDir,
		"PROJECT_TMP_DIR="+childProjectTempDir,
		"CAIRNBIN_APP_RUN_HELPER=1",
		"CAIRNBIN_APP_RUN_ARGS="+strings.Join(args, "\n"),
		"CAIRNBIN_APP_RUN_VERSION=test",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start app helper process: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	url := fmt.Sprintf("http://127.0.0.1:%d/server/healthz", port)
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(20 * time.Second)
	var response *http.Response
	var requestErr error
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("app.Run returned before serving: %v\n%s", err, output.String())
		default:
		}
		response, requestErr = client.Get(url)
		if requestErr == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if response == nil {
		_ = stdin.Close()
		select {
		case err := <-done:
			t.Fatalf("server stopped before health request: %v\n%s", err, output.String())
		default:
			for _, path := range []string{
				root, filepath.Join(root, "data"), filepath.Join(root, "data", "security"),
				filepath.Join(root, "data", "security", "geoip"), filepath.Join(root, "log"),
				filepath.Join(root, "log", "audit.log"), filepath.Join(root, "log", "audit.anchor"),
			} {
				info, statErr := os.Stat(path)
				if statErr != nil {
					t.Logf("run path %s: %v", path, statErr)
					continue
				}
				t.Logf("run path %s: mode=%#o owner=%+v", path, info.Mode().Perm(), info.Sys())
			}
			t.Fatalf("server did not answer health request before timeout: %v\n%s", requestErr, output.String())
		}
	}
	_ = response.Body.Close()
	secretsInfo, err := os.Stat(secretsFile)
	if err != nil {
		t.Fatalf("stat secrets file after startup: %v", err)
	}
	if got := secretsInfo.Mode().Perm(); got != 0o600 {
		t.Fatalf("secrets.yml permissions = %04o, want 0600", got)
	}

	_, _ = stdin.Write([]byte{1})
	_ = stdin.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("app.Run after cancellation: %v\n%s", err, output.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("app.Run did not return after context cancellation")
	}
}

func TestHealthcheckSelfRequestsHealthzAndAcceptsMaintenance(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/server/healthz" {
					t.Errorf("request = %s %s, want GET /api/v1/server/healthz", r.Method, r.URL.Path)
				}
				w.WriteHeader(status)
			}))
			defer server.Close()

			cfg := config.DefaultConfig()
			if err := healthcheckSelf(context.Background(), server.Listener.Addr().String(), cfg); err != nil {
				t.Fatalf("healthcheckSelf(%d): %v", status, err)
			}
		})
	}
}

func TestHealthcheckSelfRejectsUnexpectedStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	if err := healthcheckSelf(context.Background(), server.Listener.Addr().String(), config.DefaultConfig()); err == nil {
		t.Fatal("healthcheckSelf accepted HTTP 500")
	}
}

func projectScopedTempRootAt(tempRoot string) string {
	buildInfo, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	moduleParts := strings.Split(buildInfo.Main.Path, "/")
	if len(moduleParts) < 2 {
		return ""
	}
	return filepath.Join(tempRoot, moduleParts[len(moduleParts)-2], moduleParts[len(moduleParts)-1])
}

func TestRunAppHelperProcess(t *testing.T) {
	if os.Getenv("CAIRNBIN_APP_RUN_HELPER") != "1" {
		return
	}
	args := strings.Split(os.Getenv("CAIRNBIN_APP_RUN_ARGS"), "\n")
	cfg, err := config.Load(args)
	if err != nil {
		t.Fatalf("load app helper config: %v", err)
	}
	cfg.Version = os.Getenv("CAIRNBIN_APP_RUN_VERSION")
	cfg.CommitID = "test"
	cfg.BuildEpoch = "0"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		var signal [1]byte
		_, _ = os.Stdin.Read(signal[:])
		cancel()
	}()
	if err := Run(ctx, *cfg); err != nil {
		t.Fatalf("app.Run: %v", err)
	}
}

func TestPublicIPRefreshScheduleIsFixed(t *testing.T) {
	if schedulerTaskScheduleOverridable("public_ip_refresh") {
		t.Fatal("public_ip_refresh schedule must remain fixed")
	}
	if !schedulerTaskScheduleOverridable("ssl_renewal") {
		t.Fatal("built-in configurable task schedule must remain overridable")
	}
}

func TestHealthProbeScheduleIsFixed(t *testing.T) {
	if schedulerTaskScheduleOverridable("health_probe") {
		t.Fatal("health_probe schedule must remain fixed")
	}
}
