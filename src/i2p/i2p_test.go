package i2p

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestProviderString verifies the provider names reported in /server/healthz.
func TestProviderString(t *testing.T) {
	cases := map[Provider]string{
		ProviderNone: "none",
		ProviderI2Pd: "i2pd",
		ProviderSAM:  "sam",
	}
	for p, want := range cases {
		if got := p.String(); got != want {
			t.Errorf("Provider(%d).String() = %q, want %q", p, got, want)
		}
	}
}

func TestManagerProviderReportsInstalledBinaryDuringBootstrap(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "i2pd")
	if err := os.WriteFile(bin, []byte("i2pd fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := NewManager(context.Background(), Config{Enabled: true, Binary: bin}, http.NewServeMux())
	if got := m.Provider(); got != ProviderI2Pd {
		t.Fatalf("provider during bootstrap = %q, want i2pd", got)
	}
}

// ─── FindBinary ─────────────────────────────────────────────────────────────

func TestFindBinary_ConfiguredPathExisting(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "i2pd")
	if err := os.WriteFile(bin, []byte("#!/bin/sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := FindBinary(bin); got != bin {
		t.Errorf("FindBinary(%q) = %q; want %q", bin, got, bin)
	}
}

func TestFindBinary_ConfiguredPathMissing(t *testing.T) {
	if got := FindBinary("/nonexistent/path/to/i2pd"); got != "" {
		t.Errorf("FindBinary of missing configured path returned %q; want empty", got)
	}
}

func TestFindBinary_EmptyPath_NeverPanics(t *testing.T) {
	got := FindBinary("")
	if got != "" {
		if _, err := os.Stat(got); err != nil {
			t.Errorf("FindBinary returned %q but file does not exist: %v", got, err)
		}
	}
}

// ─── findInPath ─────────────────────────────────────────────────────────────

func TestFindInPath_NotFound(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("PATH", tmp)
	if _, err := findInPath("definitely-not-a-real-binary-xyzzy"); err == nil {
		t.Error("expected error when binary is not in PATH")
	}
}

func TestFindInPath_Found(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PATH sep and .exe suffix differ on Windows")
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "i2pd")
	if err := os.WriteFile(bin, []byte("#!/bin/sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tmp)
	got, err := findInPath("i2pd")
	if err != nil {
		t.Fatalf("findInPath returned error: %v", err)
	}
	if got != bin {
		t.Errorf("findInPath = %q; want %q", got, bin)
	}
}

func TestFindInPath_EmptyPathEnv(t *testing.T) {
	t.Setenv("PATH", "")
	if _, err := findInPath("i2pd"); err == nil {
		t.Error("expected error when PATH is empty")
	}
}

// ─── b32Address ─────────────────────────────────────────────────────────────

func TestB32Address_Deterministic(t *testing.T) {
	dest := []byte("some-fake-destination-blob-for-testing")
	a := b32Address(dest)
	b := b32Address(dest)
	if a != b {
		t.Errorf("b32Address not deterministic: %q != %q", a, b)
	}
	if !strings.HasSuffix(a, ".b32.i2p") {
		t.Errorf("b32Address(%q) missing .b32.i2p suffix", a)
	}
	if a != strings.ToLower(a) {
		t.Errorf("b32Address(%q) not lowercase", a)
	}
	if strings.ContainsAny(a, "=") {
		t.Errorf("b32Address(%q) contains padding, want unpadded", a)
	}
}

func TestB32Address_DifferentInputsDifferentOutput(t *testing.T) {
	a := b32Address([]byte("destination-one"))
	b := b32Address([]byte("destination-two"))
	if a == b {
		t.Errorf("b32Address collided for distinct inputs: %q", a)
	}
}

// ─── getI2PDConf ───────────────────────────────────────────────────────────

func TestGetI2PDConfIsolatedSAMOnly(t *testing.T) {
	out := getI2PDConf(64123, "/var/log/cairnbin/i2pd.log")
	for _, want := range []string{
		"notransit = true", "floodfill = false", "[sam]", "enabled = true",
		"port = 64123", "[http]", "[httpproxy]", "[socksproxy]", "[bob]", "[i2cp]", "[i2pcontrol]", "[upnp]",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("i2pd.conf missing %q", want)
		}
	}
	if strings.Contains(out, "type = server") {
		t.Fatal("i2pd.conf must not define an eepsite tunnel")
	}
}

// ─── ensureI2PDirs ──────────────────────────────────────────────────────────

func TestEnsureI2PDirs_CreatesExpectedTreeWithPerms(t *testing.T) {
	tmp := t.TempDir()
	configDir := filepath.Join(tmp, "config")
	dataDir := filepath.Join(tmp, "data")

	if err := ensureI2PDirs(configDir, dataDir); err != nil {
		t.Fatalf("ensureI2PDirs: %v", err)
	}

	for _, d := range []string{
		filepath.Join(configDir, "i2p"),
		filepath.Join(dataDir, "i2p"),
		filepath.Join(dataDir, "i2p", "site"),
	} {
		info, err := os.Stat(d)
		if err != nil {
			t.Fatalf("expected dir %s to exist: %v", d, err)
		}
		if !info.IsDir() {
			t.Errorf("%s is not a directory", d)
		}
		if runtime.GOOS != "windows" {
			if perm := info.Mode().Perm(); perm != 0o700 {
				t.Errorf("%s perms = %o; want 0700", d, perm)
			}
		}
	}
}

func TestPrepareReseedCertificates_CopiesTrustedCertsPrivately(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "usr", "sbin", "i2pd")
	source := filepath.Join(tmp, "usr", "share", "i2pd", "certificates", "reseed")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	certificate := []byte("test reseed certificate")
	if err := os.WriteFile(filepath.Join(source, "fixture.crt"), certificate, 0o644); err != nil {
		t.Fatal(err)
	}

	dataDir := filepath.Join(tmp, "data")
	if err := prepareReseedCertificates(bin, dataDir); err != nil {
		t.Fatalf("prepareReseedCertificates: %v", err)
	}
	destination := filepath.Join(dataDir, "i2p", "certificates", "reseed", "fixture.crt")
	content, err := os.ReadFile(destination)
	if err != nil {
		t.Fatalf("read installed certificate: %v", err)
	}
	if string(content) != string(certificate) {
		t.Fatalf("installed certificate = %q, want %q", content, certificate)
	}
	info, err := os.Stat(destination)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("installed certificate mode = %04o, want 0600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(filepath.Dir(destination))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && dirInfo.Mode().Perm() != 0o700 {
		t.Errorf("certificate directory mode = %04o, want 0700", dirInfo.Mode().Perm())
	}
}

// ─── destination key parsing ───────────────────────────────────────────────

func fakeI2PPriv() string {
	raw := make([]byte, 663)
	binary.BigEndian.PutUint16(raw[385:387], 4)
	return i2pBase64.EncodeToString(raw)
}

func TestDestinationBytesUsesI2PBase64AndCertificateLength(t *testing.T) {
	priv := fakeI2PPriv()
	decoded, err := destinationBytes(priv)
	if err != nil {
		t.Fatalf("destinationBytes: %v", err)
	}
	if len(decoded) != 391 {
		t.Fatalf("destination length = %d, want 391", len(decoded))
	}
	encoded, err := i2pBase64.DecodeString(priv)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, encoded[:391]) {
		t.Fatal("destination bytes do not match the certificate-sized prefix")
	}
}

func TestB32AddressMatchesKnownDestinationVector(t *testing.T) {
	destination, err := destinationBytes(fakeI2PPriv())
	if err != nil {
		t.Fatal(err)
	}
	const want = "2gqojishy4iphofa32eliw6kouz3g7myvxlshvq5vb6m3u24hxvq.b32.i2p"
	if got := b32Address(destination); got != want {
		t.Fatalf("b32Address() = %q, want %q", got, want)
	}
}

func TestDestinationBytesRejectsMalformedKeys(t *testing.T) {
	truncated := make([]byte, 390)
	truncated[386] = 4
	for _, value := range []string{"not-base64", fakeI2PPriv() + "\n", i2pBase64.EncodeToString(make([]byte, 386)), i2pBase64.EncodeToString(truncated)} {
		if _, err := destinationBytes(value); err == nil {
			t.Errorf("destinationBytes(%q) unexpectedly succeeded", value)
		}
	}
}

func TestWatchSAMSocketMarksSessionLost(t *testing.T) {
	m := NewManager(context.Background(), Config{Enabled: true}, http.NewServeMux())
	svc := &service{}
	m.mu.Lock()
	m.svc = svc
	m.mu.Unlock()
	watch, peer := net.Pipe()
	done := make(chan struct{})
	go func() {
		m.watchSAMSocket(svc, watch)
		close(done)
	}()
	_ = peer.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("SAM socket watcher did not detect EOF")
	}
	if got := m.Lifecycle(); got != "error" {
		t.Fatalf("lifecycle = %q, want error", got)
	}
	_ = watch.Close()
}

func TestI2PBase64UsesI2PAlphabet(t *testing.T) {
	encoded := i2pBase64.EncodeToString([]byte{0xff, 0xff})
	if !strings.Contains(encoded, "~") {
		t.Fatalf("I2P encoding %q lacks the ~ alphabet character", encoded)
	}
	decoded, err := i2pBase64.DecodeString(encoded)
	if err != nil || !bytes.Equal(decoded, []byte{0xff, 0xff}) {
		t.Fatalf("I2P base64 round trip = %x, %v", decoded, err)
	}
}

// ─── probeSAM ───────────────────────────────────────────────────────────────

func TestProbeSAM_EmptyAddress(t *testing.T) {
	if probeSAM("") {
		t.Error("probeSAM(\"\") should be false")
	}
}

func TestProbeSAM_NothingListening(t *testing.T) {
	if probeSAM("127.0.0.1:1") {
		t.Error("probeSAM should fail when nothing is listening")
	}
}

func TestProbeSAM_Listening(t *testing.T) {
	if !probeSAM(fakeSAMListener(t)) {
		t.Error("probeSAM should succeed when a SAMv3 listener answers HELLO")
	}
}

// ─── SAMv3 session ─────────────────────────────────────────────────────────

func fakeSAMServer(t *testing.T, conn net.Conn) {
	t.Helper()
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		switch {
		case strings.HasPrefix(line, "HELLO VERSION MIN=3.1 MAX=3.3"):
			_, _ = conn.Write([]byte("HELLO REPLY RESULT=OK VERSION=3.3\n"))
		case strings.HasPrefix(line, "DEST GENERATE SIGNATURE_TYPE=7"):
			_, _ = fmt.Fprintf(conn, "DEST REPLY RESULT=OK PUB=fake PRIV=%s\n", fakeI2PPriv())
		case strings.HasPrefix(line, "SESSION CREATE STYLE=STREAM"):
			_, _ = conn.Write([]byte("SESSION STATUS RESULT=OK\n"))
		case strings.HasPrefix(line, "STREAM FORWARD "):
			if !strings.Contains(line, "SILENT=true") {
				_, _ = conn.Write([]byte("STREAM STATUS RESULT=I2P_ERROR\n"))
				continue
			}
			_, _ = conn.Write([]byte("STREAM STATUS RESULT=OK\n"))
		case strings.HasPrefix(line, "QUIT"):
			return
		}
	}
}

func TestStartSAMSessionPersistsKeyAndUsesSeparateSilentForward(t *testing.T) {
	address := fakeSAMListener(t)
	path := filepath.Join(t.TempDir(), "i2p", "site", "site-keys.dat")
	var state string
	control, forward, gotAddress, err := startSAMSession(context.Background(), address, path, Config{BootstrapTimeout: 2 * time.Second}, 12345, func(value any) { state = value.(string) }, func(string) {})
	if err != nil {
		t.Fatalf("startSAMSession: %v", err)
	}
	defer func() { _ = control.Close() }()
	defer func() { _ = forward.Close() }()
	if state != "building" {
		t.Errorf("state = %q, want building until stream forward succeeds", state)
	}
	if !strings.HasSuffix(gotAddress, ".b32.i2p") {
		t.Errorf("address = %q", gotAddress)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read persisted key: %v", err)
	}
	if string(contents) != fakeI2PPriv() {
		t.Fatal("persisted key differs from generated SAM PRIV")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("key permissions = %04o, want 0600", info.Mode().Perm())
	}
}

func TestStartSAMSessionRejectsCorruptPersistedKeyWithoutRegenerating(t *testing.T) {
	address := fakeSAMListener(t)
	path := filepath.Join(t.TempDir(), "site-keys.dat")
	if err := os.WriteFile(path, []byte("corrupt-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := startSAMSession(context.Background(), address, path, Config{BootstrapTimeout: time.Second}, 12345, func(any) {}, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "invalid persisted I2P destination key") {
		t.Fatalf("error = %v", err)
	}
	contents, readErr := os.ReadFile(path)
	if readErr != nil || string(contents) != "corrupt-key" {
		t.Fatal("corrupt key was replaced")
	}
}

// ─── Manager: disabled / no-handler / opt-in gating ─────────────────────────

func TestManager_StartDisabled_NoOp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := NewManager(ctx, Config{Enabled: false}, http.NewServeMux())
	if err := m.Start(); err != nil {
		t.Fatalf("Start() with Enabled=false should be a no-op, got: %v", err)
	}
	if m.Running() {
		t.Error("Running() should be false when I2P is disabled")
	}
	if m.Address() != "" {
		t.Errorf("Address() = %q; want empty when disabled", m.Address())
	}
	if m.Provider() != ProviderNone {
		t.Errorf("Provider() = %v; want ProviderNone when disabled", m.Provider())
	}
	m.Close()
}

func TestManager_RunningDoesNotBlockDuringStartup(t *testing.T) {
	m := NewManager(context.Background(), Config{Enabled: true}, http.NewServeMux())
	m.mu.Lock()
	done := make(chan bool, 1)
	go func() { done <- m.Running() }()
	select {
	case running := <-done:
		if running {
			t.Fatal("Running() should report false while startup holds the manager lock")
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Running() blocked while startup held the manager lock")
	}
	m.mu.Unlock()
}

func TestManager_StartEnabledNoHandler_NoOp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := NewManager(ctx, Config{Enabled: true}, nil)
	if err := m.Start(); err != nil {
		t.Fatalf("Start() with nil handler should be a non-fatal no-op, got: %v", err)
	}
	if m.Running() {
		t.Error("Running() should be false when handler is nil")
	}
	m.Close()
}

func TestManager_StartEnabledNoProviderAvailable_NoOp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// No i2pd binary configured/found in this test's PATH, and the SAM
	// address points at a port nothing is listening on: neither provider
	// resolves, so Start() must return cleanly (non-fatal) with I2P off.
	tmp := t.TempDir()
	t.Setenv("PATH", tmp)

	m := NewManager(ctx, Config{
		Enabled:    true,
		Binary:     filepath.Join(tmp, "does-not-exist"),
		SAMAddress: "127.0.0.1:1",
	}, http.NewServeMux())

	if err := m.Start(); err != nil {
		t.Fatalf("Start() with no provider available should be a non-fatal no-op, got: %v", err)
	}
	if m.Running() {
		t.Error("Running() should be false when neither provider is available")
	}
	m.Close()
}

// ─── Manager: Close is idempotent and safe pre-Start ────────────────────────

func TestManager_CloseWithoutStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	m := NewManager(ctx, Config{Enabled: false}, http.NewServeMux())
	m.Close()
	m.Close() // must not panic on double-close
}

func TestManagerUpdateConfigDisablesProvider(t *testing.T) {
	m := NewManager(context.Background(), Config{Enabled: true}, http.NewServeMux())
	if err := m.UpdateConfig(Config{Enabled: false}); err != nil {
		t.Fatalf("UpdateConfig disable: %v", err)
	}
	if m.Enabled() {
		t.Fatal("manager reports enabled after disabled config")
	}
	if m.Running() {
		t.Fatal("manager is running after disabled config")
	}
}
