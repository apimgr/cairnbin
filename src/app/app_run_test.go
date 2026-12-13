package app

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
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

var projectTempModes = map[string]os.FileMode{}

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

func retainProjectTempAccess() {
	tempRoot := projectScopedTempRoot()
	runBase := filepath.Join(tempRoot, "runs")
	for _, dir := range []string{filepath.Dir(tempRoot), tempRoot, runBase} {
		info, err := os.Stat(dir)
		if err != nil {
			continue
		}
		mode := info.Mode().Perm() | 0o011
		if dir == runBase {
			mode |= 0o022
		}
		_ = os.Chmod(dir, mode)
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
	if err := os.MkdirAll(filepath.Join(tempRoot, "runs"), 0o700); err != nil {
		os.Exit(1)
	}
	for _, dir := range []string{filepath.Dir(tempRoot), tempRoot, filepath.Join(tempRoot, "runs")} {
		info, err := os.Stat(dir)
		if err == nil {
			projectTempModes[dir] = info.Mode().Perm()
		}
	}
	for _, dir := range []string{filepath.Dir(tempRoot), tempRoot, filepath.Join(tempRoot, "runs")} {
		info, err := os.Stat(dir)
		if err == nil {
			mode := info.Mode().Perm() | 0o011
			if dir == filepath.Join(tempRoot, "runs") {
				mode |= 0o022
			}
			if err := os.Chmod(dir, mode); err != nil {
				os.Exit(1)
			}
		}
	}
	testTempRoot, err := os.MkdirTemp(tempRoot, "app-tests-")
	if err != nil {
		os.Exit(1)
	}
	if err := os.Chmod(testTempRoot, 0o1733); err != nil {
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

	tempRoot := projectScopedTempRootAt("/tmp")
	if tempRoot == "" {
		t.Fatal("resolve project-scoped temp directory")
	}
	orgDir := filepath.Dir(tempRoot)
	orgInfo, err := os.Stat(orgDir)
	if err != nil {
		t.Fatalf("stat project-scoped temp organization directory: %v", err)
	}
	if err := os.Chmod(orgDir, orgInfo.Mode().Perm()|0o011); err != nil {
		t.Fatalf("allow the service identity to traverse the project temp organization directory: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(orgDir, orgInfo.Mode().Perm()) })
	runBase := filepath.Join(tempRoot, "runs")
	for _, dir := range []string{filepath.Dir(tempRoot), tempRoot, runBase} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("create project-scoped temp directory: %v", err)
		}
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat project-scoped temp directory: %v", err)
		}
		mode := info.Mode().Perm()
		if err := os.Chmod(dir, mode|0o011); err != nil {
			t.Fatalf("allow the service identity to traverse the project temp directory: %v", err)
		}
	}
	t.Cleanup(retainProjectTempAccess)
	root, err := os.MkdirTemp(runBase, "cairnbin-run-")
	if err != nil {
		t.Fatalf("create app runtime temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	if err := os.Chmod(root, 0o711); err != nil {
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
	if err := os.WriteFile(serverConfig, []byte("server:\n  address: 127.0.0.1\n  port: \""+strconv.Itoa(port)+"\"\n"), 0o600); err != nil {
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
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("open app helper control pipe: %v", err)
	}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	childEnv := make([]string, 0, len(os.Environ())+4)
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "TMPDIR=") {
			childEnv = append(childEnv, item)
		}
	}
	cmd.Env = append(childEnv, "TMPDIR=/tmp",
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
	retainProjectTempAccess()
}

func projectScopedTempRoot() string {
	if projectTempDir := os.Getenv("PROJECT_TMP_DIR"); projectTempDir != "" {
		return projectTempDir
	}
	tempRoot := os.Getenv("TMPDIR")
	if tempRoot == "" {
		tempRoot = filepath.Join(os.Getenv("HOME"), ".local", "tmp")
	}
	return projectScopedTempRootAt(tempRoot)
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
