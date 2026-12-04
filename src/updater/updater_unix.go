//go:build !windows

package updater

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
)

func preserveFileOwner(sourcePath string, target *os.File) error {
	source, err := os.Stat(sourcePath)
	if err != nil {
		return fmt.Errorf("preserve installed binary ownership")
	}
	stat, ok := source.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("preserve installed binary ownership")
	}
	if err := target.Chown(int(stat.Uid), int(stat.Gid)); err != nil {
		return fmt.Errorf("preserve installed binary ownership")
	}
	return nil
}

func validatePendingOwner(binaryPath, recordPath string) error {
	binary, err := os.Stat(binaryPath)
	if err != nil {
		return err
	}
	record, err := os.Stat(recordPath)
	if err != nil {
		return err
	}
	binaryStat, binaryOK := binary.Sys().(*syscall.Stat_t)
	recordStat, recordOK := record.Sys().(*syscall.Stat_t)
	if !binaryOK || !recordOK || binaryStat.Uid != recordStat.Uid {
		return fmt.Errorf("pending update record owner does not match installation")
	}
	return nil
}

func restorePreviousBinary(currentPath string) error {
	previous := currentPath + ".previous"
	if err := copyRecoveryBinary(previous, currentPath); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(currentPath))
	if err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func cleanupFailedBinary(string) error { return nil }

func replaceStateFile(source, target string) error { return os.Rename(source, target) }

func secureStateFile(string, string) error { return nil }

func writeServiceAttemptMarker(dir, path string, data []byte, _ string) error {
	temp, err := os.CreateTemp(dir, ".update-attempt-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempPath, path)
}

func ensureServiceAttemptDirectory(string, string) error { return nil }

func pendingModeSafe(info os.FileInfo) bool { return info.Mode().Perm()&0o077 == 0 }

func openStagedCandidate(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open staged update without following symlinks")
	}
	file := os.NewFile(uintptr(fd), path)
	if file == nil {
		_ = syscall.Close(fd)
		return nil, fmt.Errorf("open staged update failed")
	}
	return file, nil
}

func validateStagedOwner(info os.FileInfo) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("staged update ownership is unavailable")
	}
	serviceUser, err := user.Lookup(projectName)
	if err != nil {
		return fmt.Errorf("service account is unavailable for staged update")
	}
	uid, err := strconv.ParseUint(serviceUser.Uid, 10, 32)
	if err != nil || uint32(stat.Uid) != uint32(uid) {
		return fmt.Errorf("staged update is not owned by the service account")
	}
	return nil
}

func ValidateManualUpdate(binary string) error {
	resolved, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return fmt.Errorf("resolve executable")
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("executable must be a regular file")
	}
	dirInfo, err := os.Stat(filepath.Dir(resolved))
	if err != nil {
		return fmt.Errorf("inspect executable directory")
	}
	fileStat, fileOK := info.Sys().(*syscall.Stat_t)
	dirStat, dirOK := dirInfo.Sys().(*syscall.Stat_t)
	if !fileOK || !dirOK || int(fileStat.Uid) != os.Geteuid() || int(dirStat.Uid) != os.Geteuid() || dirInfo.Mode().Perm()&0o200 == 0 {
		return fmt.Errorf("manual update requires ownership of the executable and a user-writable install directory")
	}
	return nil
}

func CanManagePendingUpdate(binary string) bool {
	resolved, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return false
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && (os.Geteuid() == 0 || int(stat.Uid) == os.Geteuid())
}

// replaceBinary atomically replaces the running binary with newBinaryPath.
// On Unix, renaming over a running executable is safe — the old inode stays
// alive in memory until the process exits.
func replaceBinary(currentPath, newBinaryPath string) error {
	info, err := os.Stat(currentPath)
	if err != nil {
		return fmt.Errorf("stat current binary: %w", err)
	}

	if err := os.Rename(newBinaryPath, currentPath); err != nil {
		return fmt.Errorf("replace binary: %w", err)
	}

	if err := os.Chmod(currentPath, info.Mode()); err != nil {
		return fmt.Errorf("restore permissions: %w", err)
	}

	return nil
}

// RestartSelf replaces the current process image with the updated binary via
// syscall.Exec (Unix exec-over-self), dropping the update selector from argv so
// the new image starts the server instead of re-running the update.  This
// function does not return on success.
func RestartSelf() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return syscall.Exec(exe, restartArgs(os.Args), os.Environ())
}
