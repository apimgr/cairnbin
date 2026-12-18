package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/cairnbin/src/audit"
	"github.com/apimgr/cairnbin/src/common/email"
	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/health"
)

// criticalCheck probes the two critical subsystems defined in PART 20: the
// database connection and the ability to write files. It returns ok=true when
// both are healthy, or a reason code and message describing the fault.
func (s *Server) criticalCheck() (bool, string, string) {
	if s.db == nil {
		return false, health.ReasonDatabaseConnection, "Database connection failed"
	}
	var databaseErr error
	if probe, ok := s.db.(database.ConnectionProbe); ok {
		databaseErr = probe.CheckConnection(context.Background())
	} else {
		databaseErr = s.db.Ping()
	}
	if databaseErr != nil {
		if fallback, ok := s.db.(interface{ OfflineFallbackAvailable() bool }); !ok || !fallback.OfflineFallbackAvailable() {
			return false, health.ReasonDatabaseConnection, "Database connection failed"
		}
	}
	if !s.checkDisk() {
		return false, health.ReasonFileWrite, "Insufficient disk space for writes"
	}
	return true, "", ""
}

// maintenanceMiddleware rejects write operations with HTTP 503 while the server
// is in maintenance mode (PART 20). Reads, health checks, and the metrics
// endpoint continue to pass through so operators retain visibility.
func (s *Server) maintenanceMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if databaseState, ok := s.db.(interface{ DatabaseAnomaly() error }); ok && databaseState.DatabaseAnomaly() != nil && s.maintenance != nil {
			s.maintenance.Enter(health.ReasonDatabaseConnection, "Database integrity check failed")
		}
		if isWriteMethod(r.Method) {
			if mirror, ok := s.db.(interface{ MirrorStatus() (bool, bool, bool) }); ok {
				_, syncing, _ := mirror.MirrorStatus()
				if syncing {
					s.writeMaintenanceResponse(w, r, "database_sync", false, 5)
					return
				}
			}
		}
		if s.maintenance == nil || !s.maintenance.InMaintenance() {
			next.ServeHTTP(w, r)
			return
		}
		if !isWriteMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}

		snap := s.maintenance.Snapshot()
		s.writeMaintenanceResponse(w, r, snap.Reason, snap.SelfHealingEnabled, snap.RetrySeconds())
	})
}

func (s *Server) writeMaintenanceResponse(w http.ResponseWriter, r *http.Request, reason string, selfHealing bool, retrySeconds int) {
	w.Header().Set("Retry-After", strconv.Itoa(retrySeconds))
	w.Header().Set("X-Maintenance-Mode", "true")
	w.Header().Set("X-Maintenance-Reason", reason)
	message := i18n.Translate(i18n.LangFromRequest(r), "errors.maintenance_mode")
	clientType := detectClientType(r)
	if !strings.HasPrefix(r.URL.Path, "/api/") && clientType == "html" {
		s.renderErrorPage(w, r, http.StatusServiceUnavailable, message)
		return
	}
	if clientType == "text" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprintf(w, "ERROR: MAINTENANCE: %s\n", message)
		return
	}
	details := map[string]any{"reason": reason}
	if reason != "database_sync" {
		details["self_healing"] = selfHealing
	}
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{
		"ok":      false,
		"error":   "MAINTENANCE",
		"message": message,
		"details": details,
	})
}

func isWriteMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// maintenanceCleanup reclaims disk space during file-write self-healing (PART 20).
// It trims old backups to the configured keep count and removes rotated log files
// older than the configured retention. All actions are scoped to the data
// directory and are best-effort; failures are logged and ignored.
func (s *Server) maintenanceCleanup() {
	if s.dataDir == "" {
		return
	}
	cfg := s.liveCfg().Server.Maintenance.Cleanup

	keep := cfg.BackupKeepCount
	if keep <= 0 {
		keep = 5
	}
	s.trimBackups(filepath.Join(s.dataDir, "backup"), keep)

	retention := cfg.LogRetentionDays
	if retention <= 0 {
		retention = 7
	}
	s.trimOldLogs(filepath.Join(s.dataDir, "logs"), time.Duration(retention)*24*time.Hour)
}

// trimBackups keeps only the most recent keep backup archives in dir, deleting
// older ones (ordered by modification time, newest first).
func (s *Server) trimBackups(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type backupFile struct {
		path    string
		modTime time.Time
	}
	var files []backupFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.Contains(name, "_backup_") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, backupFile{path: filepath.Join(dir, name), modTime: info.ModTime()})
	}
	if len(files) <= keep {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].modTime.After(files[j].modTime) })
	for _, f := range files[keep:] {
		if err := os.Remove(f.path); err != nil {
			log.Printf("maintenance: cleanup could not remove backup %s: %v", f.path, err)
		}
	}
}

// trimOldLogs removes *.log files in dir whose modification time is older than
// maxAge.
func (s *Server) trimOldLogs(dir string, maxAge time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			path := filepath.Join(dir, e.Name())
			if err := os.Remove(path); err != nil {
				log.Printf("maintenance: cleanup could not remove log %s: %v", path, err)
			}
		}
	}
}

// maintenanceNotify sends lifecycle maintenance notifications to the configured
// admin contact (PART 17). It is a no-op when email or that contact is absent.
func (s *Server) maintenanceNotify(event string, snap health.Snapshot) {
	if event == "exit" {
		defer s.clearMaintenanceState()
	}
	if event == "exhausted" {
		s.auditLog(nil, audit.Entry{
			Event:    "server.self_healing_exhausted",
			Severity: audit.SeverityWarn,
			Result:   audit.ResultFailure,
			Reason:   snap.Reason,
			Details:  map[string]any{"attempts": snap.Attempts},
		})
	}
	cfg := s.liveCfg()
	if event == "enter" && !cfg.Server.Maintenance.Notify.OnEnter || event == "exit" && !cfg.Server.Maintenance.Notify.OnExit {
		return
	}
	if event != "enter" && event != "exit" && event != "exhausted" {
		return
	}
	baseURL := cfg.StartupBaseURL()
	m := email.New(&cfg.Server.Notifications.Email, cfg.Web.SiteTitle, baseURL, cfg.ResolveFQDN(), cfg.Server.Lang)
	if !m.Enabled() {
		return
	}
	to := strings.TrimSpace(cfg.AdminEmail())
	if to == "" {
		return
	}
	vars := map[string]string{
		"reason": snap.Reason,
		"since":  snap.Since.UTC().Format(time.RFC3339),
	}
	template := "maintenance_entered"
	switch event {
	case "exhausted":
		template = "self_healing_exhausted"
		vars["attempts"] = strconv.Itoa(snap.Attempts)
	case "exit":
		template = "maintenance_recovered"
		cause := "self_healing"
		if previous := s.restartMaintenanceSnapshot(); previous != nil {
			cause = "operator_restart"
			vars["since"] = previous.Since.UTC().Format(time.RFC3339)
		}
		status := "degraded"
		if ok, _, _ := s.criticalCheck(); ok {
			status = "healthy"
		}
		vars = map[string]string{
			"cause":        i18n.Translate(cfg.Server.Lang, "email.templates.maintenance_recovered.cause_"+cause),
			"recovered_at": time.Now().UTC().Format(time.RFC3339),
			"status":       i18n.Translate(cfg.Server.Lang, "email.templates.maintenance_recovered.status_"+status),
		}
	}
	if err := m.Send(to, template, vars); err != nil {
		log.Printf("maintenance: %s notification send failed: %v", event, err)
	}
}
