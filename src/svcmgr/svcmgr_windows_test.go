//go:build windows

package svcmgr

import (
	"testing"

	"golang.org/x/sys/windows/svc"
)

func TestWindowsServiceExecuteReturnsApplicationFailure(t *testing.T) {
	ws := &windowsService{
		startWithStop: func(<-chan struct{}) uint32 { return 78 },
		stop:          make(chan struct{}),
		stopSignal:    make(chan struct{}),
	}
	statuses := make(chan svc.Status, 2)
	done, exitCode := ws.Execute(nil, make(chan svc.ChangeRequest), statuses)
	if done {
		t.Fatal("Execute reported that the service should continue")
	}
	if exitCode != 78 {
		t.Fatalf("Execute exit code = %d, want 78", exitCode)
	}
	if got := <-statuses; got.State != svc.StartPending {
		t.Fatalf("first status = %v, want StartPending", got.State)
	}
	if got := <-statuses; got.State != svc.Running {
		t.Fatalf("second status = %v, want Running", got.State)
	}
}
