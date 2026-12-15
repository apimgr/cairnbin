package i2p

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// osProcess wraps a running i2pd child process, tracking liveness and
// providing a graceful-then-forced shutdown, mirroring how bine manages
// the Tor child process in src/tor/tor.go.
type osProcess struct {
	mu      sync.Mutex
	cmd     *exec.Cmd
	done    chan struct{}
	err     error
	pidPath string
}

// startI2Pd launches the dedicated router with only the app-generated config
// and empty tunnel definitions; the eepsite itself is owned by SAM.
func startI2Pd(bin, configPath, dataDir, tunnelsPath, tunnelsDir string) (*osProcess, error) {
	args := []string{
		"--conf", configPath,
		"--tunconf", tunnelsPath,
		"--tunnelsdir", tunnelsDir,
		"--datadir", dataDir,
		"--pidfile", filepath.Join(dataDir, "i2pd.pid"),
	}

	cmd := exec.Command(bin, args...)
	setParentDeathSignal(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("exec i2pd: %w", err)
	}

	// i2pd process PID is persisted to {data_dir}/i2p/i2pd.pid (Model A only)
	// so operators can locate the managed child process on disk.
	pidPath := filepath.Join(dataDir, "i2pd.pid")
	if writeErr := writeSecureI2PFile(pidPath, []byte(fmt.Sprintf("%d\n", cmd.Process.Pid))); writeErr != nil {
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("write i2pd pid file: %w", writeErr)
	}

	p := &osProcess{cmd: cmd, done: make(chan struct{}), pidPath: pidPath}
	go func() {
		waitErr := cmd.Wait()
		p.mu.Lock()
		p.err = waitErr
		p.mu.Unlock()
		close(p.done)
	}()
	return p, nil
}

// Alive reports whether the i2pd process is still running.
func (p *osProcess) Alive() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// shutdownGrace is how long Close waits for i2pd to exit after SIGTERM
// before escalating to SIGKILL.
const shutdownGrace = 10 * time.Second

// Close terminates the i2pd process: SIGTERM first, escalating to SIGKILL
// if it has not exited within shutdownGrace.
func (p *osProcess) Close() error {
	p.mu.Lock()
	cmd := p.cmd
	pidPath := p.pidPath
	p.mu.Unlock()
	defer func() {
		if pidPath != "" {
			_ = os.Remove(pidPath)
		}
	}()
	if cmd == nil || cmd.Process == nil || !p.Alive() {
		return nil
	}
	_ = terminateGracefully(cmd)
	select {
	case <-p.done:
		return nil
	case <-time.After(shutdownGrace):
		_ = cmd.Process.Kill()
		<-p.done
		return nil
	}
}
