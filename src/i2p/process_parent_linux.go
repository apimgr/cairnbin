//go:build linux

package i2p

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func setParentDeathSignal(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
}

func reapStaleI2Pd(pidPath, binary, configPath, dataDir string) error {
	contents, err := os.ReadFile(pidPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(contents)))
	if err != nil || pid <= 1 {
		return fmt.Errorf("invalid pid file")
	}
	processDir := filepath.Join("/proc", strconv.Itoa(pid))
	commandLine, err := os.ReadFile(filepath.Join(processDir, "cmdline"))
	if errors.Is(err, os.ErrNotExist) {
		return os.Remove(pidPath)
	}
	if err != nil {
		return err
	}
	args := bytes.Split(commandLine, []byte{0})
	if !hasProcessArg(args, "--conf", configPath) || !hasProcessArg(args, "--datadir", dataDir) {
		return os.Remove(pidPath)
	}
	processPath, err := os.Readlink(filepath.Join(processDir, "exe"))
	if err != nil {
		return err
	}
	wantedPath, err := filepath.EvalSymlinks(binary)
	if err != nil {
		wantedPath = binary
	}
	if filepath.Clean(processPath) != filepath.Clean(wantedPath) {
		return os.Remove(pidPath)
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(processDir); errors.Is(err, os.ErrNotExist) {
			return os.Remove(pidPath)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return os.Remove(pidPath)
}

func hasProcessArg(args [][]byte, name, value string) bool {
	for index := 0; index+1 < len(args); index++ {
		if string(args[index]) == name && string(args[index+1]) == value {
			return true
		}
	}
	return false
}
