//go:build windows

package svcmgr

import (
	"fmt"
	"log"
	"time"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// IsWindowsService reports whether the process was started by the Windows
// Service Control Manager (SCM). Returns false when running interactively.
func IsWindowsService() bool {
	ok, err := svc.IsWindowsService()
	if err != nil {
		return false
	}
	return ok
}

// isPrivileged is an alias for isElevated for backward compatibility.
func isPrivileged() bool { return isElevated() }

// isWindowsServiceInstalled reports whether the service is registered with the
// Service Control Manager. Used by needsEscalationForService to decide whether
// managing it requires an elevated (administrator) token.
func isWindowsServiceInstalled() bool {
	m, err := mgr.Connect()
	if err != nil {
		return false
	}
	defer m.Disconnect()

	s, err := m.OpenService(appName)
	if err != nil {
		return false
	}
	s.Close()
	return true
}

// StopWindowsServiceForUpdate stops the installed service and waits until its
// process has released the executable before an elevated rollback.
func StopWindowsServiceForUpdate() error {
	if !isElevated() {
		return fmt.Errorf("administrator privileges are required to stop the service")
	}
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(appName)
	if err != nil {
		return err
	}
	defer service.Close()
	status, err := service.Query()
	if err != nil {
		return err
	}
	if status.State == svc.Stopped {
		return nil
	}
	if _, err := service.Control(svc.Stop); err != nil {
		status, queryErr := service.Query()
		if queryErr != nil || status.State != svc.StopPending && status.State != svc.Stopped {
			return err
		}
	}
	return waitWindowsServiceState(service, svc.Stopped)
}

// StartWindowsServiceForUpdate starts the restored service and waits until the
// SCM reports it Running.
func StartWindowsServiceForUpdate() error {
	if !isElevated() {
		return fmt.Errorf("administrator privileges are required to start the service")
	}
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(appName)
	if err != nil {
		return err
	}
	defer service.Close()
	status, err := service.Query()
	if err != nil {
		return err
	}
	if status.State == svc.Running {
		return nil
	}
	if status.State != svc.StartPending {
		if err := service.Start(); err != nil {
			status, queryErr := service.Query()
			if queryErr != nil || status.State != svc.StartPending && status.State != svc.Running {
				return err
			}
		}
	}
	return waitWindowsServiceState(service, svc.Running)
}

func waitWindowsServiceState(service *mgr.Service, expected svc.State) error {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		status, err := service.Query()
		if err != nil {
			return err
		}
		if status.State == expected {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("Windows service did not reach SCM state %d", expected)
}

// windowsService wraps a user-supplied start function as a svc.Handler.
// The function is expected to block for the lifetime of the service.
type windowsService struct {
	start         func()
	startWithStop func(<-chan struct{}) uint32
	stop          chan struct{}
	stopSignal    chan struct{}
}

// Execute implements svc.Handler. It transitions the service through
// StartPending → Running, runs start() in a goroutine, then waits for a
// Stop or Shutdown command before returning.
func (ws *windowsService) Execute(_ []string, r <-chan svc.ChangeRequest, s chan<- svc.Status) (bool, uint32) {
	s <- svc.Status{State: svc.StartPending}

	finished := make(chan uint32, 1)
	go func() {
		var exitCode uint32
		if ws.startWithStop != nil {
			exitCode = ws.startWithStop(ws.stopSignal)
		} else {
			ws.start()
		}
		close(ws.stop)
		finished <- exitCode
	}()

	s <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}

	for {
		select {
		case exitCode := <-finished:
			return false, exitCode
		case c, ok := <-r:
			if !ok {
				return false, 0
			}
			switch c.Cmd {
			case svc.Stop, svc.Shutdown:
				s <- svc.Status{State: svc.StopPending}
				if ws.stopSignal != nil {
					close(ws.stopSignal)
				}
				select {
				case <-finished:
				case <-time.After(20 * time.Second):
				}
				return false, 0
			default:
				log.Printf("service: unexpected control request #%d", c)
			}
		}
	}
}

// RunAsWindowsService starts the Windows SCM service loop with appName as
// the service name. start is called in a goroutine and must block for the
// duration of the service; when SCM sends Stop/Shutdown the handler returns
// and the process exits cleanly.
func RunAsWindowsService(appName string, start func()) error {
	ws := &windowsService{
		start: start,
		stop:  make(chan struct{}),
	}
	return svc.Run(appName, ws)
}

// RunAsWindowsServiceWithStop passes SCM stop/shutdown notifications to the
// service body so it can drain requests and complete its graceful shutdown.
func RunAsWindowsServiceWithStop(appName string, start func(<-chan struct{})) error {
	return RunAsWindowsServiceWithStopAndExit(appName, func(stop <-chan struct{}) uint32 {
		start(stop)
		return 0
	})
}

// RunAsWindowsServiceWithStopAndExit reports the application exit code to the
// Service Control Manager when the service body returns.
func RunAsWindowsServiceWithStopAndExit(appName string, start func(<-chan struct{}) uint32) error {
	ws := &windowsService{startWithStop: start, stop: make(chan struct{}), stopSignal: make(chan struct{})}
	return svc.Run(appName, ws)
}
