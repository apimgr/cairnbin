//go:build windows

package updater

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func preserveFileOwner(sourcePath string, target *os.File) error {
	descriptor, err := windows.GetNamedSecurityInfo(sourcePath, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read installed binary ACL")
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return fmt.Errorf("read installed binary owner")
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return fmt.Errorf("read installed binary ACL")
	}
	targetPath, err := windows.UTF16PtrFromString(target.Name())
	if err != nil {
		return fmt.Errorf("open temporary binary for ACL preservation")
	}
	handle, err := windows.CreateFile(targetPath, windows.WRITE_DAC|windows.WRITE_OWNER,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return fmt.Errorf("open temporary binary for ACL preservation")
	}
	securityErr := windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION, owner, nil, dacl, nil)
	closeErr := windows.CloseHandle(handle)
	if securityErr != nil {
		return fmt.Errorf("preserve installed binary ACL")
	}
	if closeErr != nil {
		return fmt.Errorf("close temporary binary ACL handle")
	}
	return nil
}

func validatePendingOwner(binaryPath, recordPath string) error {
	ownerOf := func(path string) (*windows.SID, error) {
		descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
		if err != nil {
			return nil, err
		}
		owner, _, err := descriptor.Owner()
		return owner, err
	}
	binaryOwner, err := ownerOf(binaryPath)
	if err != nil {
		return fmt.Errorf("read installed binary owner")
	}
	recordOwner, err := ownerOf(recordPath)
	if err != nil || !windows.EqualSid(binaryOwner, recordOwner) {
		return fmt.Errorf("pending update record owner does not match installation")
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
	if windows.GetCurrentProcessToken().IsElevated() {
		return nil
	}
	currentUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("identify current Windows user")
	}
	descriptor, err := windows.GetNamedSecurityInfo(resolved, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read executable owner")
	}
	owner, _, err := descriptor.Owner()
	if err != nil || !windows.EqualSid(owner, currentUser.User.Sid) {
		return fmt.Errorf("manual update requires ownership of the executable")
	}
	temp, err := os.CreateTemp(filepath.Dir(resolved), ".update-write-check-*")
	if err != nil {
		return fmt.Errorf("manual update requires a user-writable install directory")
	}
	tempPath := temp.Name()
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("check install directory write access")
	}
	if err := os.Remove(tempPath); err != nil {
		return fmt.Errorf("remove install directory write check")
	}
	return nil
}

func CanManagePendingUpdate(binary string) bool {
	if windows.GetCurrentProcessToken().IsElevated() {
		return true
	}
	resolved, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return false
	}
	descriptor, err := windows.GetNamedSecurityInfo(resolved, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return false
	}
	currentUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && windows.EqualSid(owner, currentUser.User.Sid)
}

func restorePreviousBinary(currentPath string) error {
	failed := currentPath + ".failed"
	if _, err := os.Lstat(failed); err == nil {
		return fmt.Errorf("failed candidate cleanup is pending")
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(currentPath, failed); err != nil {
		return err
	}
	if err := copyRecoveryBinary(currentPath+".previous", currentPath); err != nil {
		_ = os.Rename(failed, currentPath)
		return err
	}
	return nil
}

func cleanupFailedBinary(currentPath string) error {
	failed := currentPath + ".failed"
	path, err := windows.UTF16PtrFromString(failed)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(path, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT); err != nil {
		return fmt.Errorf("schedule failed candidate cleanup")
	}
	return nil
}

func replaceStateFile(source, target string) error {
	sourcePath, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	targetPath, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(sourcePath, targetPath, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

func secureStateFile(tempPath, targetPath string) error {
	const suffix = ".update-pending.json"
	if !strings.HasSuffix(targetPath, suffix) {
		return nil
	}
	sourcePath := strings.TrimSuffix(targetPath, suffix)
	if _, err := os.Stat(targetPath); err == nil {
		sourcePath = targetPath
	} else if !os.IsNotExist(err) {
		return err
	}
	descriptor, err := windows.GetNamedSecurityInfo(sourcePath, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read update state ACL")
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return fmt.Errorf("read update state owner")
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return fmt.Errorf("read update state ACL")
	}
	handle, err := windows.CreateFile(windows.StringToUTF16Ptr(tempPath), windows.WRITE_DAC|windows.WRITE_OWNER, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return fmt.Errorf("open update state for ACL protection")
	}
	defer windows.CloseHandle(handle)
	if err := windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION, owner, nil, dacl, nil); err != nil {
		return fmt.Errorf("protect update state ACL")
	}
	return nil
}

func writeServiceAttemptMarker(dir, path string, data []byte, serviceName string) (returnErr error) {
	temp, err := os.CreateTemp(dir, ".update-attempt-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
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
	descriptor, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read service update directory ACL")
	}
	serviceSID, _, _, err := windows.LookupSID("", "NT SERVICE\\"+serviceName)
	if err != nil {
		return fmt.Errorf("resolve Windows service account")
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return fmt.Errorf("read service update directory ACL")
	}
	handle, err := windows.CreateFile(windows.StringToUTF16Ptr(tempPath), windows.WRITE_DAC|windows.WRITE_OWNER,
		windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return fmt.Errorf("open service update marker for ACL assignment")
	}
	aclErr := withServiceOwnerPrivilege(func() error {
		return windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION, serviceSID, nil, dacl, nil)
	})
	closeErr := windows.CloseHandle(handle)
	if aclErr != nil {
		return fmt.Errorf("assign service update marker ACL")
	}
	if closeErr != nil {
		return fmt.Errorf("close service update marker ACL handle")
	}
	if err := replaceStateFile(tempPath, path); err != nil {
		return err
	}
	return nil
}

func ensureServiceAttemptDirectory(dir, serviceName string) error {
	serviceSID, _, _, err := windows.LookupSID("", "NT SERVICE\\"+serviceName)
	if err != nil {
		return fmt.Errorf("resolve Windows service account")
	}
	if err := withServiceOwnerPrivilege(func() error {
		return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, serviceSID, nil, nil, nil)
	}); err != nil {
		return fmt.Errorf("assign service update directory owner")
	}
	return nil
}

func withServiceOwnerPrivilege(action func() error) (returnErr error) {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_ADJUST_PRIVILEGES, &token); err != nil {
		return err
	}
	defer token.Close()
	name, err := windows.UTF16PtrFromString("SeRestorePrivilege")
	if err != nil {
		return err
	}
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, name, &luid); err != nil {
		return err
	}
	previous := windows.Tokenprivileges{PrivilegeCount: 1}
	previous.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
	var original windows.Tokenprivileges
	if err := windows.AdjustTokenPrivileges(token, false, &previous, uint32(unsafe.Sizeof(original)), &original, nil); err != nil {
		return err
	}
	defer func() {
		if err := windows.AdjustTokenPrivileges(token, false, &original, uint32(unsafe.Sizeof(original)), nil, nil); returnErr == nil && err != nil {
			returnErr = err
		}
	}()
	return action()
}

func pendingModeSafe(os.FileInfo) bool { return true }

func openStagedCandidate(string) (*os.File, error) {
	return nil, fmt.Errorf("staged automatic updates are unavailable on Windows")
}

func validateStagedOwner(os.FileInfo) error {
	return fmt.Errorf("staged automatic updates are unavailable on Windows")
}

// replaceBinary replaces the running binary on Windows.
// Windows cannot rename over a running executable, so we rename the current
// binary to .old and move the new binary into its place.  The .old file is
// still locked by this process, so it is scheduled for deletion at the next
// reboot — otherwise every update would orphan a copy of the old binary.
func replaceBinary(currentPath, newBinaryPath string) error {
	oldPath := currentPath + ".old"

	// Remove any leftover .old file from a previous update.
	os.Remove(oldPath)

	// Rename the running binary out of the way.
	if err := os.Rename(currentPath, oldPath); err != nil {
		return fmt.Errorf("rename current binary: %w", err)
	}

	// Move the new binary into place.
	if err := os.Rename(newBinaryPath, currentPath); err != nil {
		// Attempt to restore the original binary.
		os.Rename(oldPath, currentPath)
		return fmt.Errorf("move new binary: %w", err)
	}

	// Schedule the old binary for deletion on reboot (MOVEFILE_DELAY_UNTIL_REBOOT).
	// Best effort: the swap above has already succeeded, so a scheduling failure
	// must not abort the install. Failing here would report "update failed" and
	// skip RestartSelf, leaving the new binary on disk but the old image still
	// running. The stale .old copy is a harmless leftover, so log and continue.
	oldPathPtr, err := windows.UTF16PtrFromString(oldPath)
	if err == nil {
		err = windows.MoveFileEx(oldPathPtr, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT)
	}
	if err != nil {
		log.Printf("updater: could not schedule %s for deletion at reboot: %v", oldPath, err)
	}

	return nil
}

// RestartSelf spawns a new instance of the updated binary and exits the
// current process.  Windows does not support exec-over-self.  The update
// selector is dropped from argv so the new process starts the server instead
// of re-running the update.
func RestartSelf() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}

	cmd := exec.Command(exe, restartArgs(os.Args)[1:]...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start new process: %w", err)
	}

	time.Sleep(100 * time.Millisecond)
	os.Exit(0)
	// unreachable
	return nil
}
