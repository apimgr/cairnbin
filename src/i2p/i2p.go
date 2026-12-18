// Package i2p manages an optional I2P eepsite for the cairnbin server.
// Unlike Tor, I2P is opt-in: no port is allocated and no session is
// established unless Config.Enabled is explicitly true (PART 31.2).
//
// Two provider models are supported, resolved in priority order at Start():
//
//  1. Model A — a local i2pd binary is found: the server writes a private
//     router config and empty tunnel files, then manages the i2pd process.
//  2. Model B — no i2pd binary, but a SAMv3 bridge answers at
//     the explicitly configured Config.SAMAddress: the server speaks the raw
//     SAMv3 text protocol over net.Conn to create a STREAM session and
//     forward it to the local backend listener.
//
// If neither provider is available the eepsite is disabled with a
// non-fatal WARN log — I2P is always best-effort, never blocks startup.
//
// Neither provider prepends a PROXY-protocol header, so the backend
// listener here is a plain loopback net.Listener (unlike tor.go's
// proxyproto-wrapped listener).
package i2p

import (
	"context"
	"fmt"
	"log"
	"math/rand"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// backendPortRangeLo/Hi bound the random-unused-port scan used for the
// dedicated I2P backend listener — the same 64000-64999 range the server
// uses for its own clearnet port and the Tor backend listener.
const (
	backendPortRangeLo = 64000
	backendPortRangeHi = 64999
)

// listenBackendLoopback binds the dedicated plain backend listener on a
// random unused loopback port in the 64000-64999 range, using the same
// random-unused-port detection the server uses for its own port.
func listenBackendLoopback() (net.Listener, error) {
	span := backendPortRangeHi - backendPortRangeLo + 1
	for _, offset := range rand.Perm(span) {
		port := backendPortRangeLo + offset
		if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			return ln, nil
		}
	}
	return nil, fmt.Errorf("no unused port found in %d-%d", backendPortRangeLo, backendPortRangeHi)
}

// commonI2PdPaths lists well-known i2pd binary locations per OS.
var commonI2PdPaths = map[string][]string{
	"linux":   {"/usr/bin/i2pd", "/usr/sbin/i2pd", "/usr/local/bin/i2pd", "/bin/i2pd"},
	"darwin":  {"/usr/local/bin/i2pd", "/opt/homebrew/bin/i2pd"},
	"windows": {`C:\Program Files\i2pd\i2pd.exe`, `C:\Program Files (x86)\i2pd\i2pd.exe`},
	"freebsd": {"/usr/local/bin/i2pd"},
	"openbsd": {"/usr/local/bin/i2pd"},
	"netbsd":  {"/usr/local/bin/i2pd"},
}

// FindBinary locates the i2pd binary. Returns empty string if not found.
// Checks (in order, per PART 31.2): configured path, common OS locations,
// PATH lookup.
func FindBinary(configuredPath string) string {
	if configuredPath != "" {
		if _, err := os.Stat(configuredPath); err == nil {
			return configuredPath
		}
		return ""
	}
	for _, p := range commonI2PdPaths[runtime.GOOS] {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if p, err := findInPath("i2pd"); err == nil {
		return p
	}
	return ""
}

func findInPath(name string) (string, error) {
	pathEnv := os.Getenv("PATH")
	if pathEnv == "" {
		return "", fmt.Errorf("PATH empty")
	}
	sep := ":"
	if runtime.GOOS == "windows" {
		sep = ";"
		if !strings.HasSuffix(name, ".exe") {
			name += ".exe"
		}
	}
	for _, dir := range strings.Split(pathEnv, sep) {
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("not found in PATH")
}

// Provider identifies which I2P backend a running Manager is using.
type Provider int

const (
	// ProviderNone means I2P is disabled or unavailable.
	ProviderNone Provider = iota
	// ProviderI2Pd means a local i2pd binary is being managed directly.
	ProviderI2Pd
	// ProviderSAM means a SAMv3 bridge is being used (no local binary).
	ProviderSAM
)

// Config holds I2P-related configuration; mirrors config.I2PConfig.
type Config struct {
	Enabled          bool
	Binary           string
	SAMAddress       string
	VirtualPort      int
	InboundLength    int
	OutboundLength   int
	InboundQuantity  int
	OutboundQuantity int
	SignatureType    int
	BootstrapTimeout time.Duration

	// Directory paths resolved at startup.
	// {config_dir} — tunnels.conf written here (Model A only)
	ConfigDir string
	// {data_dir} — I2P destination keys
	DataDir string
	// {log_dir} — i2pd.log (Model A only)
	LogDir string
}

// service holds a running I2P instance.
type service struct {
	provider      Provider
	samAddress    string
	address       string // full {base32}.b32.i2p address
	cmd           *osProcess
	samConn       net.Conn
	forwardConn   net.Conn
	backendLn     net.Listener
	backendServer *http.Server
}

// Manager owns the I2P eepsite lifecycle.
type Manager struct {
	mu             sync.Mutex
	enabled        atomic.Bool
	addressMu      sync.RWMutex
	pendingAddress string
	svc            *service
	cfg            Config
	handler        http.Handler
	ctx            context.Context
	cancel         context.CancelFunc
	provider       atomic.Int32
	lifecycle      atomic.Value
}

// NewManager returns a Manager. Call Start() to launch the eepsite.
// handler is the server's own HTTP router — the eepsite backend listener
// serves it directly, identical to how the Tor hidden service backend works.
func NewManager(ctx context.Context, cfg Config, handler http.Handler) *Manager {
	child, cancel := context.WithCancel(ctx)
	m := &Manager{
		cfg:     cfg,
		handler: handler,
		ctx:     child,
		cancel:  cancel,
	}
	m.enabled.Store(cfg.Enabled)
	if cfg.Enabled {
		m.lifecycle.Store("starting")
		if FindBinary(cfg.Binary) != "" {
			m.provider.Store(int32(ProviderI2Pd))
		}
	} else {
		m.lifecycle.Store("disabled")
	}
	return m
}

// Start resolves an I2P provider and launches the eepsite. Returns nil
// (non-fatal) if I2P is disabled, or if neither provider is available.
func (m *Manager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.svc != nil || !m.cfg.Enabled {
		return nil
	}
	return m.startLocked()
}

// UpdateConfig stops the current provider and starts it again with the new
// settings. Disabled configs remain inert and allocate no backend resources.
func (m *Manager) UpdateConfig(cfg Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closeSvcLocked()
	m.cfg = cfg
	m.provider.Store(int32(ProviderNone))
	m.enabled.Store(cfg.Enabled)
	if !cfg.Enabled {
		m.lifecycle.Store("disabled")
		return nil
	}
	m.lifecycle.Store("starting")
	return m.startLocked()
}

// Enabled reports whether the operator opted into I2P, independent of whether
// a provider is currently available.
func (m *Manager) Enabled() bool {
	return m != nil && m.enabled.Load()
}

func (m *Manager) startLocked() error {
	if !m.cfg.Enabled {
		m.lifecycle.Store("disabled")
		return nil
	}
	if m.handler == nil {
		log.Printf("I2P: no HTTP handler configured, eepsite disabled")
		m.provider.Store(int32(ProviderNone))
		m.lifecycle.Store("disabled")
		return nil
	}
	if m.Lifecycle() == "error" {
		if provider := m.Provider(); provider != ProviderNone {
			return m.startKnownProviderLocked(provider)
		}
	}

	m.lifecycle.Store("starting")
	bin := FindBinary(m.cfg.Binary)
	provider := ProviderNone
	if bin != "" {
		provider = ProviderI2Pd
	} else if samReachable(m.ctx, m.cfg.SAMAddress) {
		provider = ProviderSAM
	}
	m.provider.Store(int32(provider))
	if provider == ProviderNone {
		m.lifecycle.Store("no_provider")
		log.Printf("I2P: no i2pd binary found and no reachable SAM bridge, eepsite disabled")
		return nil
	}
	return m.startKnownProviderLocked(provider)
}

func (m *Manager) startKnownProviderLocked(provider Provider) error {
	bin := ""
	if provider == ProviderI2Pd {
		bin = FindBinary(m.cfg.Binary)
		if bin == "" {
			m.lifecycle.Store("error")
			return fmt.Errorf("i2pd binary is no longer available")
		}
	}
	m.provider.Store(int32(provider))
	m.lifecycle.Store("starting")
	if err := m.startProviderLocked(bin, provider); err != nil {
		m.lifecycle.Store("error")
		return err
	}
	m.lifecycle.Store("running")
	return nil
}

// probeSAM performs a short-timeout TCP dial to see whether a SAM bridge is
// listening. It completes a SAM HELLO handshake before accepting the provider.
func probeSAM(addr string) bool {
	return samReachable(context.Background(), addr)
}

// startI2PdLocked launches and manages a local i2pd process (Model A).
func (m *Manager) startProviderLocked(bin string, provider Provider) error {
	if err := ensureI2PDirs(m.cfg.ConfigDir, m.cfg.DataDir); err != nil {
		return fmt.Errorf("i2p dirs: %w", err)
	}

	rawLn, err := listenBackendLoopback()
	if err != nil {
		return fmt.Errorf("i2p backend listen: %w", err)
	}
	backendPort := rawLn.Addr().(*net.TCPAddr).Port
	backendServer := &http.Server{Handler: m.handler}
	go func() {
		if serveErr := backendServer.Serve(rawLn); serveErr != nil && serveErr != http.ErrServerClosed {
			log.Printf("I2P: backend server error: %v", serveErr)
		}
	}()

	var proc *osProcess
	samAddress := m.cfg.SAMAddress
	if provider == ProviderI2Pd {
		if err := prepareReseedCertificates(bin, m.cfg.DataDir); err != nil {
			_ = backendServer.Close()
			return fmt.Errorf("i2pd reseed certificates: %w", err)
		}
		var err error
		samAddress, proc, err = m.startDedicatedI2Pd(bin)
		if err != nil {
			_ = backendServer.Close()
			return err
		}
	}
	if err := ensurePrivateI2PDir(filepath.Join(m.cfg.DataDir, "i2p", "site")); err != nil {
		if proc != nil {
			_ = proc.Close()
		}
		_ = backendServer.Close()
		return fmt.Errorf("i2p site directory: %w", err)
	}
	keyPath := filepath.Join(m.cfg.DataDir, "i2p", "site", "site-keys.dat")
	control, forward, address, err := startSAMSession(m.ctx, samAddress, keyPath, m.cfg, backendPort, m.lifecycle.Store, m.setPendingAddress)
	if err != nil {
		m.addressMu.Lock()
		m.pendingAddress = ""
		m.addressMu.Unlock()
		if proc != nil {
			_ = proc.Close()
		}
		_ = backendServer.Close()
		return err
	}

	svc := &service{
		provider:      provider,
		samAddress:    samAddress,
		address:       address,
		cmd:           proc,
		samConn:       control,
		forwardConn:   forward,
		backendLn:     rawLn,
		backendServer: backendServer,
	}
	m.svc = svc
	go m.watchSAMSocket(svc, control)
	go m.watchSAMSocket(svc, forward)
	log.Printf("I2P eepsite ready (%s)", provider)
	return nil
}

func (m *Manager) watchSAMSocket(svc *service, conn net.Conn) {
	var probe [1]byte
	_, err := conn.Read(probe[:])
	if err == nil {
		err = fmt.Errorf("unexpected data on an idle SAM socket")
	}
	if m.ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	if m.svc == svc {
		m.lifecycle.Store("error")
		log.Printf("I2P: SAM session socket closed: %v", err)
	}
	m.mu.Unlock()
}

func (m *Manager) startDedicatedI2Pd(bin string) (string, *osProcess, error) {
	confDir := filepath.Join(m.cfg.ConfigDir, "i2p")
	dataDir := filepath.Join(m.cfg.DataDir, "i2p")
	confPath := filepath.Join(confDir, "i2pd.conf")
	tunnelsPath := filepath.Join(confDir, "tunnels.conf")
	tunnelsDir := filepath.Join(confDir, "tunnels.d")
	if err := ensurePrivateI2PDir(confDir); err != nil {
		return "", nil, fmt.Errorf("i2pd config directory: %w", err)
	}
	if err := reapStaleI2Pd(filepath.Join(dataDir, "i2pd.pid"), bin, confPath, dataDir); err != nil {
		return "", nil, fmt.Errorf("reap stale i2pd: %w", err)
	}
	portListener, err := listenBackendLoopback()
	if err != nil {
		return "", nil, fmt.Errorf("allocate i2pd SAM port: %w", err)
	}
	samPort := portListener.Addr().(*net.TCPAddr).Port
	_ = portListener.Close()
	if err := updateI2PConf(confPath, []byte(getI2PDConf(samPort, filepath.Join(m.cfg.LogDir, "i2pd.log")))); err != nil {
		return "", nil, fmt.Errorf("write i2pd.conf: %w", err)
	}
	if err := updateI2PConf(tunnelsPath, nil); err != nil {
		return "", nil, fmt.Errorf("write tunnels.conf: %w", err)
	}
	if err := os.MkdirAll(tunnelsDir, 0o700); err != nil {
		return "", nil, fmt.Errorf("create tunnels.d: %w", err)
	}
	if entries, err := os.ReadDir(tunnelsDir); err != nil {
		return "", nil, fmt.Errorf("read tunnels.d: %w", err)
	} else if len(entries) != 0 {
		return "", nil, fmt.Errorf("tunnels.d must be empty")
	}
	proc, err := startI2Pd(bin, confPath, dataDir, tunnelsPath, tunnelsDir)
	if err != nil {
		return "", nil, fmt.Errorf("start i2pd: %w", err)
	}
	address := fmt.Sprintf("127.0.0.1:%d", samPort)
	deadline := time.Now().Add(60 * time.Second)
	for {
		if conn, _, dialErr := samDial(m.ctx, address); dialErr == nil {
			_ = conn.Close()
			return address, proc, nil
		}
		if !proc.Alive() {
			_ = proc.Close()
			return "", nil, fmt.Errorf("i2pd exited before its SAM port opened; see i2pd.log")
		}
		if time.Now().After(deadline) {
			_ = proc.Close()
			return "", nil, fmt.Errorf("i2pd SAM port not ready after 60 seconds; see i2pd.log")
		}
		select {
		case <-m.ctx.Done():
			_ = proc.Close()
			return "", nil, m.ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func getI2PDConf(samPort int, logPath string) string {
	return fmt.Sprintf(`daemon = false
ipv4 = true
ipv6 = false
notransit = true
floodfill = false
log = file
logfile = %s
loglevel = warn

[http]
enabled = false
[httpproxy]
enabled = false
[socksproxy]
enabled = false
[sam]
enabled = true
address = 127.0.0.1
port = %d
[bob]
enabled = false
[i2cp]
enabled = false
[i2pcontrol]
enabled = false
[upnp]
enabled = false
`, logPath, samPort)
}

func updateI2PConf(path string, content []byte) error {
	return writeSecureI2PFile(path, content)
}

// prepareReseedCertificates copies the package's public trust certificates
// into i2pd's app-owned datadir. i2pd resolves certificates relative to its
// datadir, which this process deliberately isolates from the system router.
func prepareReseedCertificates(bin, dataDir string) error {
	binDir := filepath.Dir(bin)
	sources := []string{
		filepath.Clean(filepath.Join(binDir, "..", "share", "i2pd", "certificates", "reseed")),
		filepath.Join(binDir, "share", "i2pd", "certificates", "reseed"),
		"/usr/share/i2pd/certificates/reseed",
		"/usr/local/share/i2pd/certificates/reseed",
		"/usr/local/etc/i2pd/certificates/reseed",
	}
	var source string
	var certs []os.DirEntry
	for _, candidate := range sources {
		entries, err := os.ReadDir(candidate)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".crt") {
				continue
			}
			info, err := entry.Info()
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			certs = append(certs, entry)
		}
		if len(certs) > 0 {
			source = candidate
			break
		}
	}
	if len(certs) == 0 {
		return fmt.Errorf("no .crt trust certificates found in standard i2pd reseed certificate directories")
	}

	destination := filepath.Join(dataDir, "i2p", "certificates", "reseed")
	if err := ensurePrivateI2PDir(destination); err != nil {
		return fmt.Errorf("prepare private certificate directory: %w", err)
	}
	for _, cert := range certs {
		path := filepath.Join(destination, cert.Name())
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink at %s", path)
		}
		content, err := os.ReadFile(filepath.Join(source, cert.Name()))
		if err != nil {
			return fmt.Errorf("read %s: %w", cert.Name(), err)
		}
		if len(content) == 0 {
			return fmt.Errorf("certificate %s is empty", cert.Name())
		}
		if err := writeSecureI2PFile(path, content); err != nil {
			return fmt.Errorf("install %s: %w", cert.Name(), err)
		}
	}
	return nil
}

func ensurePrivateI2PDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("expected a private directory at %s", path)
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return err
	}
	if err := os.Chown(path, os.Getuid(), os.Getgid()); err != nil && runtime.GOOS != "windows" {
		return err
	}
	return nil
}

func (m *Manager) setPendingAddress(address string) {
	m.addressMu.Lock()
	newAddress := m.pendingAddress == "" && address != ""
	m.pendingAddress = address
	m.addressMu.Unlock()
	if newAddress {
		log.Printf("I2P: %s", address)
	}
}

// Close shuts down the I2P eepsite and its backend listener.
func (m *Manager) Close() {
	// Stop the monitor before waiting for its mutex. A provider restart can
	// otherwise keep shutdown waiting on this lock.
	m.cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closeSvcLocked()
	m.provider.Store(int32(ProviderNone))
	m.lifecycle.Store("disabled")
}

func (m *Manager) closeSvcLocked() {
	m.addressMu.Lock()
	m.pendingAddress = ""
	m.addressMu.Unlock()
	if m.svc == nil {
		return
	}
	if m.svc.forwardConn != nil {
		_ = m.svc.forwardConn.Close()
	}
	if m.svc.samConn != nil {
		_ = m.svc.samConn.Close()
	}
	if m.svc.cmd != nil {
		_ = m.svc.cmd.Close()
	}
	if m.svc.backendServer != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = m.svc.backendServer.Shutdown(shutdownCtx)
		cancel()
	}
	m.svc = nil
}

// Restart stops the eepsite and starts it again, reusing the persisted
// destination key so the .b32.i2p address is unchanged. Used by the
// i2p_health scheduled task (PART 18) when the provider is found down.
func (m *Manager) Restart() error {
	if err := m.ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ctx.Err(); err != nil {
		return err
	}
	m.closeSvcLocked()
	return m.startLocked()
}

// Running returns true when the eepsite is active.
func (m *Manager) Running() bool {
	// Startup and restart hold mu while waiting for the provider destination.
	// Status checks happen on request paths, so do not block the HTTP server
	// behind that potentially long wait.
	if !m.mu.TryLock() {
		return false
	}
	defer m.mu.Unlock()
	return m.svc != nil
}

// Address returns the full {base32}.b32.i2p address, or empty string if
// not running.
func (m *Manager) Address() string {
	m.addressMu.RLock()
	address := m.pendingAddress
	m.addressMu.RUnlock()
	if address != "" {
		return address
	}
	if !m.mu.TryLock() {
		return ""
	}
	defer m.mu.Unlock()
	if m.svc != nil {
		address = m.svc.address
	}
	return address
}

// String returns the provider name used in health responses: "i2pd", "sam",
// or "none".
func (p Provider) String() string {
	switch p {
	case ProviderI2Pd:
		return "i2pd"
	case ProviderSAM:
		return "sam"
	default:
		return "none"
	}
}

// Provider returns which backend the running Manager is using.
func (m *Manager) Provider() Provider {
	return Provider(m.provider.Load())
}

// Lifecycle returns the current operator-facing I2P state.
func (m *Manager) Lifecycle() string {
	state, _ := m.lifecycle.Load().(string)
	if state == "" {
		return "disabled"
	}
	return state
}

// Monitor watches the running eepsite and restarts it if it becomes
// unresponsive. Runs in its own goroutine; exits when ctx is cancelled.
func (m *Manager) Monitor() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	var previous *service
	probeFailures := 0
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
			m.mu.Lock()
			svc := m.svc
			m.mu.Unlock()
			if svc == nil {
				previous = nil
				probeFailures = 0
				continue
			}
			if svc != previous {
				previous = svc
				probeFailures = 0
			}
			childExited := svc.provider == ProviderI2Pd && svc.cmd != nil && !svc.cmd.Alive()
			if childExited {
				probeFailures = 3
			} else if samReachable(m.ctx, svc.samAddress) {
				probeFailures = 0
			} else {
				probeFailures++
			}
			needsRestart := childExited || probeFailures >= 3 || m.Lifecycle() == "error"
			if !needsRestart {
				continue
			}
			if m.ctx.Err() != nil {
				return
			}
			m.lifecycle.Store("error")
			log.Printf("I2P: provider is unavailable, restarting")
			m.mu.Lock()
			if m.ctx.Err() == nil && m.svc == svc {
				m.closeSvcLocked()
				if err := m.startLocked(); err != nil {
					log.Printf("I2P: restart failed: %v", err)
				}
			}
			m.mu.Unlock()
			previous = nil
			probeFailures = 0
		}
	}
}

// ensureI2PDirs creates all required I2P directories with 0700 permissions
// and enforces ownership to match the process UID/GID, even if the
// directories already existed (mirrors ensureTorDirs). Chown failures are
// fatal on non-Windows; Windows has no chown support and relies instead on
// inherited ACLs from the user profile.
func ensureI2PDirs(configDir, dataDir string) error {
	dirs := []string{
		filepath.Join(configDir, "i2p"),
		filepath.Join(dataDir, "i2p"),
		filepath.Join(dataDir, "i2p", "site"),
	}
	uid := os.Getuid()
	gid := os.Getgid()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("mkdir %s: %w", d, err)
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return fmt.Errorf("chmod %s: %w", d, err)
		}
		if err := os.Chown(d, uid, gid); err != nil {
			if runtime.GOOS != "windows" {
				return fmt.Errorf("chown %s: %w", d, err)
			}
		}
	}
	return nil
}

// writeSecureI2PFile writes content to path with 0600 permissions, enforcing
// both the mode and ownership even if the file already existed (mirrors
// writeSecureTorFile). Chown failures are fatal on non-Windows; Windows has
// no chown support and relies instead on inherited ACLs.
func writeSecureI2PFile(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create parent dir: %w", err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		return fmt.Errorf("write file: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("chmod file: %w", err)
	}
	if err := os.Chown(path, os.Getuid(), os.Getgid()); err != nil {
		if runtime.GOOS != "windows" {
			return fmt.Errorf("chown file: %w", err)
		}
	}
	return nil
}
