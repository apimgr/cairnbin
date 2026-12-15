package i2p

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeI2PdScript writes a POSIX shell "i2pd" stand-in that traps SIGTERM
// and exits cleanly, so startI2Pd/Alive/Close can be exercised without a
// real i2pd binary. Skips on Windows (no /bin/sh, no SIGTERM semantics).
func fakeI2PdScript(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}
	tmp := t.TempDir()
	script := filepath.Join(tmp, "fake-i2pd.sh")
	body := "#!/bin/sh\ntrap 'exit 0' TERM\nwhile true; do sleep 1; done\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

// fakeI2PdScriptWithDestination emulates the dedicated i2pd SAM listener by
// launching the test binary's helper process on the configured SAM port.
func fakeI2PdScriptWithDestination(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary requires a POSIX shell")
	}
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "usr", "sbin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(binDir, "fake-i2pd-with-dest.sh")
	certDir := filepath.Join(tmp, "usr", "share", "i2pd", "certificates", "reseed")
	if err := os.MkdirAll(certDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(certDir, "fixture.crt"), []byte("test reseed certificate"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("I2P_FAKE_TEST_BINARY", os.Args[0])
	body := `#!/bin/sh
conf=""
take_next=""
for arg in "$@"; do
  if [ -n "$take_next" ]; then
    conf="$arg"
    take_next=""
    continue
  fi
  case "$arg" in
    --conf=*) conf="${arg#--conf=}" ;;
    --conf) take_next="1" ;;
  esac
done
port=$(awk -F ' = ' '$1 == "port" { print $2 }' "$conf")
I2P_FAKE_SAM_PORT="$port" exec "$I2P_FAKE_TEST_BINARY" -test.run='^TestI2PdSAMHelper$'
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestI2PdSAMHelper(t *testing.T) {
	port := os.Getenv("I2P_FAKE_SAM_PORT")
	if port == "" {
		return
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go serveFakeSAM(conn)
	}
}

func serveFakeSAM(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		switch {
		case strings.HasPrefix(line, "HELLO "):
			_, _ = conn.Write([]byte("HELLO REPLY RESULT=OK VERSION=3.3\n"))
		case strings.HasPrefix(line, "DEST GENERATE "):
			raw := make([]byte, 663)
			raw[386] = 4
			priv := i2pBase64.EncodeToString(raw)
			_, _ = fmt.Fprintf(conn, "DEST REPLY RESULT=OK PUB=fake PRIV=%s\n", priv)
		case strings.HasPrefix(line, "SESSION CREATE "):
			_, _ = conn.Write([]byte("SESSION STATUS RESULT=OK\n"))
		case strings.HasPrefix(line, "STREAM FORWARD "):
			_, _ = conn.Write([]byte("STREAM STATUS RESULT=OK\n"))
		case strings.HasPrefix(line, "QUIT"):
			return
		}
	}
}

func TestStartI2Pd_AliveThenGracefulClose(t *testing.T) {
	bin := fakeI2PdScript(t)
	tmp := t.TempDir()

	proc, err := startI2Pd(bin, filepath.Join(tmp, "config", "i2p", "i2pd.conf"), filepath.Join(tmp, "data", "i2p"), filepath.Join(tmp, "config", "i2p", "tunnels.conf"), filepath.Join(tmp, "config", "i2p", "tunnels.d"))
	if err != nil {
		t.Fatalf("startI2Pd: %v", err)
	}

	// Give the process a moment to actually start running.
	time.Sleep(100 * time.Millisecond)
	if !proc.Alive() {
		t.Fatal("expected fake i2pd process to be alive")
	}

	closeDone := make(chan error, 1)
	go func() { closeDone <- proc.Close() }()

	select {
	case err := <-closeDone:
		if err != nil {
			t.Errorf("Close() returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close() did not return within 5s (SIGTERM handling stuck)")
	}

	if proc.Alive() {
		t.Error("expected process to be dead after Close()")
	}
}

func TestStartI2Pd_CloseIsIdempotent(t *testing.T) {
	bin := fakeI2PdScript(t)
	tmp := t.TempDir()

	proc, err := startI2Pd(bin, filepath.Join(tmp, "config", "i2p", "i2pd.conf"), filepath.Join(tmp, "data", "i2p"), filepath.Join(tmp, "config", "i2p", "tunnels.conf"), filepath.Join(tmp, "config", "i2p", "tunnels.d"))
	if err != nil {
		t.Fatalf("startI2Pd: %v", err)
	}
	if err := proc.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := proc.Close(); err != nil {
		t.Fatalf("second Close should be a safe no-op, got: %v", err)
	}
}

func TestStartI2Pd_InvalidBinary(t *testing.T) {
	tmp := t.TempDir()
	_, err := startI2Pd(filepath.Join(tmp, "does-not-exist"), filepath.Join(tmp, "i2pd.conf"), filepath.Join(tmp, "data"), filepath.Join(tmp, "tunnels.conf"), filepath.Join(tmp, "tunnels.d"))
	if err == nil {
		t.Error("expected error when the i2pd binary does not exist")
	}
}
