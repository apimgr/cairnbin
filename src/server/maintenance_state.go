package server

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apimgr/cairnbin/src/audit"
	"github.com/apimgr/cairnbin/src/health"
)

type persistedMaintenanceState struct {
	Reason  string    `json:"reason"`
	Message string    `json:"message"`
	Since   time.Time `json:"since"`
}

func (s *Server) maintenanceStatePath() string {
	if s.dataDir == "" {
		return ""
	}
	return filepath.Join(s.dataDir, "maintenance.state")
}

func (s *Server) loadMaintenanceState() *persistedMaintenanceState {
	path := s.maintenanceStatePath()
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("maintenance: could not read persisted state: %v", err)
		}
		return nil
	}
	var state persistedMaintenanceState
	if err := json.Unmarshal(data, &state); err != nil || state.Since.IsZero() ||
		(state.Reason != health.ReasonDatabaseConnection && state.Reason != health.ReasonFileWrite) {
		log.Printf("maintenance: persisted state is invalid")
		return nil
	}
	state.Message = strings.TrimSpace(state.Message)
	if state.Message == "" {
		state.Message = "Critical system check failed"
	}
	return &state
}

func (s *Server) persistMaintenanceState(reason, message string) {
	path := s.maintenanceStatePath()
	if path == "" {
		return
	}
	state := persistedMaintenanceState{Reason: reason, Message: message, Since: time.Now().UTC()}
	data, err := json.Marshal(state)
	if err != nil {
		log.Printf("maintenance: could not encode persisted state: %v", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		log.Printf("maintenance: could not create state directory: %v", err)
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".maintenance-*.tmp")
	if err != nil {
		log.Printf("maintenance: could not create state file: %v", err)
		return
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		log.Printf("maintenance: could not secure state file: %v", err)
		return
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		log.Printf("maintenance: could not write state file: %v", err)
		return
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		log.Printf("maintenance: could not sync state file: %v", err)
		return
	}
	if err := tmp.Close(); err != nil {
		log.Printf("maintenance: could not close state file: %v", err)
		return
	}
	if err := os.Rename(tmpPath, path); err != nil {
		log.Printf("maintenance: could not persist state file: %v", err)
		return
	}
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		if err := dir.Sync(); err != nil {
			log.Printf("maintenance: could not sync state directory: %v", err)
		}
		_ = dir.Close()
	}
}

func (s *Server) clearMaintenanceState() {
	path := s.maintenanceStatePath()
	if path != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			log.Printf("maintenance: could not clear persisted state: %v", err)
		}
	}
	s.maintenanceStateMu.Lock()
	s.restartMaintenance = nil
	s.maintenanceStateMu.Unlock()
}

func (s *Server) restartMaintenanceSnapshot() *persistedMaintenanceState {
	s.maintenanceStateMu.Lock()
	defer s.maintenanceStateMu.Unlock()
	if s.restartMaintenance == nil {
		return nil
	}
	copy := *s.restartMaintenance
	return &copy
}

func (s *Server) restoreMaintenanceState() {
	state := s.loadMaintenanceState()
	if state == nil || s.maintenance == nil {
		return
	}
	s.maintenanceStateMu.Lock()
	s.restartMaintenance = state
	s.maintenanceStateMu.Unlock()
	s.maintenance.RestoreMaintenance(state.Reason, state.Message, state.Since)
	log.Printf("maintenance: restoring prior maintenance state for startup recovery")
}

func (s *Server) maintenanceTransition(entered bool, reason string) {
	event := "server.maintenance_exited"
	if entered {
		event = "server.maintenance_entered"
		snap := s.maintenance.Snapshot()
		s.persistMaintenanceState(reason, snap.Message)
	}
	s.auditLog(nil, audit.Entry{
		Event:    event,
		Severity: audit.SeverityWarn,
		Result:   audit.ResultSuccess,
		Reason:   reason,
	})
}
