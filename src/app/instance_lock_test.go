package app

import (
	"testing"
)

func TestInstanceLockAllowsSharedStartsAndProtectsReset(t *testing.T) {
	configDir := t.TempDir()
	first, err := acquireSharedInstanceLock(configDir)
	if err != nil {
		t.Fatalf("acquire first shared lock: %v", err)
	}
	defer func() { _ = first.Unlock() }()
	second, err := acquireSharedInstanceLock(configDir)
	if err != nil {
		t.Fatalf("acquire second shared lock: %v", err)
	}
	defer func() { _ = second.Unlock() }()
	if err := acquireExclusiveInstanceLock(first); err == nil {
		t.Fatal("exclusive reset lock succeeded while another instance held a shared lock")
	}
	if err := second.Unlock(); err != nil {
		t.Fatalf("release second shared lock: %v", err)
	}
	if err := acquireExclusiveInstanceLock(first); err != nil {
		t.Fatalf("acquire exclusive reset lock after other instance stopped: %v", err)
	}
	if _, err := acquireSharedInstanceLock(configDir); err == nil {
		t.Fatal("new instance acquired shared lock during reset")
	}
}
