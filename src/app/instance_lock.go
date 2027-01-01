package app

import (
	"fmt"
	"path/filepath"

	"github.com/gofrs/flock"
)

func acquireSharedInstanceLock(configDir string) (*flock.Flock, error) {
	lock := flock.New(filepath.Join(configDir, "instance.lock"))
	acquired, err := lock.TryRLock()
	if err != nil {
		return nil, fmt.Errorf("acquire instance lock: %w", err)
	}
	if !acquired {
		return nil, fmt.Errorf("already running")
	}
	return lock, nil
}

func acquireExclusiveInstanceLock(lock *flock.Flock) error {
	if err := lock.Unlock(); err != nil {
		return fmt.Errorf("release shared instance lock: %w", err)
	}
	acquired, err := lock.TryLock()
	if err != nil {
		return fmt.Errorf("acquire exclusive instance lock: %w", err)
	}
	if !acquired {
		return fmt.Errorf("already running")
	}
	return nil
}
