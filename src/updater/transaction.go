package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const updateAttemptEnv = "CAIRNBIN_UPDATE_ATTEMPT"

// PendingUpdate records an installed candidate until it passes startup
// readiness. It contains no credentials and is written atomically beside the
// installed binary.
type PendingUpdate struct {
	PreviousVersion  string `json:"previous_version"`
	AttemptedVersion string `json:"attempted_version"`
	InstallPath      string `json:"install_path"`
	Attempt          string `json:"attempt,omitempty"`
	AttemptConsumed  bool   `json:"attempt_consumed,omitempty"`
}

// PendingUpdatePath returns the protected transaction record beside binary.
func PendingUpdatePath(binary string) string { return binary + ".update-pending.json" }

// ReadyMarkerPath returns the data-directory marker written after local
// readiness succeeds.
func ReadyMarkerPath(dataDir, version string) string {
	return filepath.Join(dataDir, "update", version+".ready")
}

// UpdateAttemptMarkerPath returns the Windows service handoff marker.
func UpdateAttemptMarkerPath(dataDir, version string) string {
	return filepath.Join(dataDir, "update", version+".attempt")
}

// UpdateAttemptConsumedPath returns the atomically consumed Windows marker.
func UpdateAttemptConsumedPath(dataDir, version string) string {
	return UpdateAttemptMarkerPath(dataDir, version) + ".consumed"
}

// ClearWindowsUpdateAttemptMarkers removes the unconsumed and consumed
// one-shot markers during elevated rollback or finalization.
func ClearWindowsUpdateAttemptMarkers(dataDir, version string) error {
	if !validUpdateVersion(version) {
		return fmt.Errorf("invalid update version")
	}
	return removeWindowsAttemptMarkers(dataDir, version)
}

// WriteWindowsUpdateAttempt creates the one-shot handoff before an SCM restart.
func WriteWindowsUpdateAttempt(dataDir, version, serviceName string) error {
	if !validUpdateVersion(version) {
		return fmt.Errorf("invalid update version")
	}
	if strings.TrimSpace(serviceName) == "" {
		return fmt.Errorf("windows service name is required")
	}
	dir := filepath.Join(dataDir, "update")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := ensureServiceAttemptDirectory(dir, serviceName); err != nil {
		return err
	}
	if err := removeWindowsAttemptMarkers(dataDir, version); err != nil {
		return err
	}
	return writeServiceAttemptMarker(dir, UpdateAttemptMarkerPath(dataDir, version), []byte(version+"\n"), serviceName)
}

// ConsumeWindowsUpdateAttempt consumes the service-writable marker with one rename.
func ConsumeWindowsUpdateAttempt(binary, dataDir, version string) (*PendingUpdate, bool, error) {
	if !validUpdateVersion(version) {
		return nil, false, fmt.Errorf("invalid update version")
	}
	pending, err := ReadPendingUpdate(binary)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if pending.Attempt != version || pending.AttemptedVersion != version {
		return pending, false, nil
	}
	marker := UpdateAttemptMarkerPath(dataDir, version)
	info, err := os.Lstat(marker)
	if errors.Is(err, os.ErrNotExist) {
		return pending, false, nil
	}
	if err != nil {
		return pending, false, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return pending, false, fmt.Errorf("update attempt marker has unsafe type")
	}
	content, err := os.ReadFile(marker)
	if err != nil {
		return pending, false, err
	}
	if strings.TrimSpace(string(content)) != version {
		return pending, false, fmt.Errorf("update attempt marker does not match pending version")
	}
	if err := os.Rename(marker, UpdateAttemptConsumedPath(dataDir, version)); err != nil {
		return pending, false, err
	}
	return pending, true, nil
}

func validUpdateVersion(version string) bool {
	if version == "" || version != strings.TrimSpace(version) || version == "." || version == ".." {
		return false
	}
	for _, char := range version {
		allowed := char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || strings.ContainsRune("._+-", char)
		if !allowed {
			return false
		}
	}
	return true
}

// ClearReadyMarker removes only the readiness marker for the attempted
// version so stale state cannot finalize a new transaction.
func ClearReadyMarker(dataDir, version string) error {
	if strings.TrimSpace(version) == "" || strings.ContainsAny(version, `/\\`) {
		return fmt.Errorf("invalid update version")
	}
	err := os.Remove(ReadyMarkerPath(dataDir, version))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func copyRecoveryBinary(sourcePath, targetPath string) (returnErr error) {
	info, err := os.Lstat(sourcePath)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("previous update binary is unavailable")
	}
	source, err := os.Open(sourcePath)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := source.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close recovery binary: %w", closeErr))
		}
	}()
	temp, err := os.CreateTemp(filepath.Dir(targetPath), ".rollback-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if _, err := io.Copy(temp, source); err != nil {
		_ = temp.Close()
		return err
	}
	if err := preserveFileOwner(sourcePath, temp); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Chmod(info.Mode().Perm()); err != nil {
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
	return replaceStateFile(tempPath, targetPath)
}

// ReadPendingUpdate reads a regular pending record without following a
// symlink and rejects records that name a different installation path.
func ReadPendingUpdate(binary string) (*PendingUpdate, error) {
	resolved, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return nil, err
	}
	path := PendingUpdatePath(resolved)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || !pendingModeSafe(info) {
		return nil, fmt.Errorf("pending update record has unsafe type or permissions")
	}
	if _, err := os.Stat(resolved); err != nil || validatePendingOwner(resolved, path) != nil {
		return nil, fmt.Errorf("pending update record has unsafe ownership")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var pending PendingUpdate
	if err := json.Unmarshal(data, &pending); err != nil {
		return nil, fmt.Errorf("pending update record is invalid")
	}
	if pending.InstallPath != resolved || strings.TrimSpace(pending.AttemptedVersion) == "" || strings.TrimSpace(pending.PreviousVersion) == "" {
		return nil, fmt.Errorf("pending update record does not match this installation")
	}
	return &pending, nil
}

// WritePendingUpdate atomically records an update after its previous binary has
// been preserved at binary + ".previous".
func WritePendingUpdate(binary, previousVersion, attemptedVersion string) error {
	resolved, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return fmt.Errorf("resolve installed binary")
	}
	if strings.TrimSpace(previousVersion) == "" || strings.TrimSpace(attemptedVersion) == "" {
		return fmt.Errorf("update versions are required")
	}
	if _, err := os.Lstat(resolved + ".previous"); err != nil {
		return fmt.Errorf("previous binary must be preserved before writing pending state")
	}
	pending := PendingUpdate{
		PreviousVersion: previousVersion, AttemptedVersion: attemptedVersion,
		InstallPath: resolved, Attempt: attemptedVersion,
	}
	data, err := json.Marshal(pending)
	if err != nil {
		return err
	}
	return writeAtomicFile(PendingUpdatePath(resolved), append(data, '\n'), 0o600)
}

// PreserveCurrentAndWritePending preserves the installed binary before
// recording the attempted replacement. It refuses symlinks and existing
// transaction state so a failed update cannot overwrite the recovery copy.
func PreserveCurrentAndWritePending(binary, previousVersion, attemptedVersion string) (returnErr error) {
	resolved, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return fmt.Errorf("resolve installed binary")
	}
	info, err := os.Lstat(resolved)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("installed binary is not a regular file")
	}
	if _, err := os.Lstat(PendingUpdatePath(resolved)); err == nil {
		return fmt.Errorf("another update is pending")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	previous := resolved + ".previous"
	if _, err := os.Lstat(previous); err == nil {
		return fmt.Errorf("previous binary already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	source, err := os.Open(resolved)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := source.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close installed binary: %w", closeErr))
		}
	}()
	opened, err := source.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return fmt.Errorf("installed binary changed while opening")
	}
	tmp, err := os.CreateTemp(filepath.Dir(resolved), ".previous-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := io.Copy(tmp, source); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := preserveFileOwner(resolved, tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, previous); err != nil {
		return err
	}
	if err := WritePendingUpdate(resolved, previousVersion, attemptedVersion); err != nil {
		_ = os.Remove(previous)
		return err
	}
	return nil
}

// ConsumeUpdateAttempt atomically consumes the one-time service-start marker.
func ConsumeUpdateAttempt(binary, version string) (bool, error) {
	pending, err := ReadPendingUpdate(binary)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if pending.Attempt != version || pending.AttemptConsumed {
		return false, nil
	}
	pending.AttemptConsumed = true
	data, err := json.Marshal(pending)
	if err != nil {
		return false, err
	}
	if err := writeAtomicFile(PendingUpdatePath(pending.InstallPath), append(data, '\n'), 0o600); err != nil {
		return false, err
	}
	return true, nil
}

// MarkReady writes the version marker only after the server has passed its
// listener and local health checks.
func MarkReady(dataDir, version string) error {
	if strings.TrimSpace(version) == "" || strings.ContainsAny(version, `/\\`) {
		return fmt.Errorf("invalid update version")
	}
	dir := filepath.Join(dataDir, "update")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return writeAtomicFile(ReadyMarkerPath(dataDir, version), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600)
}

// WaitForReadyMarker waits for a regular, timestamped readiness marker for the
// candidate version. The caller supplies the startup deadline.
func WaitForReadyMarker(ctx context.Context, dataDir, version string) error {
	if !validUpdateVersion(version) {
		return fmt.Errorf("invalid update version")
	}
	check := func() (bool, error) {
		path := ReadyMarkerPath(dataDir, version)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return false, fmt.Errorf("update readiness marker has unsafe type")
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return false, err
		}
		if _, err := time.Parse(time.RFC3339, strings.TrimSpace(string(content))); err != nil {
			return false, fmt.Errorf("update readiness marker is invalid")
		}
		return true, nil
	}
	if ready, err := check(); ready || err != nil {
		return err
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			ready, err := check()
			if ready || err != nil {
				return err
			}
		}
	}
}

// UpdateAttemptVersion returns the attempt marker passed to the replacement
// process by the Unix updater.
func UpdateAttemptVersion() string { return strings.TrimSpace(os.Getenv(updateAttemptEnv)) }

// StartReadinessWatchdog returns a completion function and starts a bounded
// timer. If the caller does not report readiness before timeout, exit is
// invoked with a failure status.
func StartReadinessWatchdog(timeout time.Duration, exit func(int)) func() {
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ready := make(chan struct{})
	var once sync.Once
	go func() {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-ready:
		case <-timer.C:
			exit(1)
		}
	}()
	return func() { once.Do(func() { close(ready) }) }
}

// FinalizePendingUpdate clears transaction state only when the matching ready
// marker exists.
func FinalizePendingUpdate(binary, dataDir, runningVersion string) error {
	pending, err := ReadPendingUpdate(binary)
	if err != nil {
		return err
	}
	if pending.AttemptedVersion != runningVersion {
		return fmt.Errorf("running version does not match pending update")
	}
	readyInfo, err := os.Lstat(ReadyMarkerPath(dataDir, runningVersion))
	if err != nil || !readyInfo.Mode().IsRegular() || readyInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("matching update readiness marker is absent")
	}
	if err := os.Remove(ReadyMarkerPath(dataDir, runningVersion)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(PendingUpdatePath(pending.InstallPath)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(pending.InstallPath + ".previous"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := removeWindowsAttemptMarkers(dataDir, runningVersion); err != nil {
		return err
	}
	return nil
}

// PendingRecovery describes the startup action taken for an installed update.
type PendingRecovery struct {
	Attempted  *PendingUpdate
	Finalized  *PendingUpdate
	RolledBack *PendingUpdate
}

// RecoverPendingUpdate handles the pending record before ordinary startup.
// A matching one-time attempt marker skips recovery; a matching ready marker
// finalizes; every other pending state restores the previous binary.
func RecoverPendingUpdate(binary, dataDir, runningVersion string, windowsHandoff bool) (PendingRecovery, error) {
	return RecoverPendingUpdateWithCallback(binary, dataDir, runningVersion, windowsHandoff, nil)
}

// RecoverPendingUpdateWithCallback reports the rollback decision before it
// changes the installed binary, allowing callers to persist the start event.
func RecoverPendingUpdateWithCallback(binary, dataDir, runningVersion string, windowsHandoff bool, onRollback func(*PendingUpdate)) (PendingRecovery, error) {
	var result PendingRecovery
	pending, err := ReadPendingUpdate(binary)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if pending.AttemptedVersion == runningVersion {
		consumed := false
		if windowsHandoff {
			_, consumed, err = ConsumeWindowsUpdateAttempt(binary, dataDir, runningVersion)
		} else {
			consumed, err = ConsumeUpdateAttempt(binary, runningVersion)
		}
		if err != nil {
			return result, err
		}
		if consumed || (!windowsHandoff && UpdateAttemptVersion() == runningVersion) {
			result.Attempted = pending
			return result, nil
		}
	}
	readyPath := ReadyMarkerPath(dataDir, pending.AttemptedVersion)
	if readyInfo, readyErr := os.Lstat(readyPath); readyErr == nil && readyInfo.Mode().IsRegular() && readyInfo.Mode()&os.ModeSymlink == 0 && pending.AttemptedVersion == runningVersion {
		if err := FinalizePendingUpdate(binary, dataDir, runningVersion); err != nil {
			return result, err
		}
		result.Finalized = pending
		return result, nil
	} else if readyErr != nil && !errors.Is(readyErr, os.ErrNotExist) {
		return result, readyErr
	}
	if onRollback != nil {
		onRollback(pending)
	}
	if err := restorePreviousBinary(pending.InstallPath); err != nil {
		return result, fmt.Errorf("restore previous update binary")
	}
	if err := cleanupFailedBinary(pending.InstallPath); err != nil {
		return result, err
	}
	if err := os.Remove(PendingUpdatePath(pending.InstallPath)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	if err := os.Remove(pending.InstallPath + ".previous"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	if err := os.Remove(readyPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	if err := removeWindowsAttemptMarkers(dataDir, pending.AttemptedVersion); err != nil {
		return result, err
	}
	result.RolledBack = pending
	return result, nil
}

func removeWindowsAttemptMarkers(dataDir, version string) error {
	for _, path := range []string{UpdateAttemptMarkerPath(dataDir, version), UpdateAttemptConsumedPath(dataDir, version)} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func writeAtomicFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".update-state-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer func() { _ = os.Remove(tmp) }()
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return err
	}
	if err := secureStateFile(tmp, path); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := replaceStateFile(tmp, path); err != nil {
		return err
	}
	if directory, err := os.Open(dir); err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
	return nil
}
