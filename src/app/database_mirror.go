package app

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/apimgr/cairnbin/src/audit"
	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/task"
)

type databaseMirrorLifecycle interface {
	MirrorStatus() (degraded, syncing, usable bool)
	MirrorReplaying() bool
	ConflictCount() uint64
	DrainMirrorConflicts() ([]database.MirrorConflict, error)
	AcknowledgeMirrorConflicts([]int64) error
	MirrorReplayCount() uint64
	MirrorDegradedSince() time.Time
	MirrorOutageCounts() (uint64, uint64)
}

type databaseMirrorMonitor struct {
	mirror         databaseMirrorLifecycle
	repeat         time.Duration
	alertsEnabled  bool
	operatorEmail  string
	mailer         task.Mailer
	log            func(string, string, ...string)
	stderr         io.Writer
	audit          *audit.Writer
	active         bool
	since          time.Time
	lastLog        time.Time
	lastEmail      time.Time
	replayStart    uint64
	conflictsStart uint64
}

func startDatabaseMirrorMonitor(
	ctx context.Context,
	mirror databaseMirrorLifecycle,
	repeat time.Duration,
	alertsEnabled bool,
	operatorEmail string,
	mailer task.Mailer,
	logFn func(string, string, ...string),
	stderr io.Writer,
	auditWriter *audit.Writer,
) {
	if mirror == nil {
		return
	}
	if repeat <= 0 {
		repeat = 24 * time.Hour
	}
	monitor := &databaseMirrorMonitor{
		mirror: mirror, repeat: repeat, alertsEnabled: alertsEnabled,
		operatorEmail: operatorEmail, mailer: mailer, log: logFn,
		stderr: stderr, audit: auditWriter,
	}
	go func() {
		monitor.check(time.Now().UTC())
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				monitor.check(now.UTC())
			}
		}
	}()
}

func (m *databaseMirrorMonitor) check(now time.Time) {
	if m.mirror == nil {
		return
	}
	degraded, syncing, usable := m.mirror.MirrorStatus()
	replaying := m.mirror.MirrorReplaying()
	m.emitConflicts(now)
	if !m.active {
		if !degraded || !usable {
			return
		}
		m.active = true
		m.since = m.mirror.MirrorDegradedSince()
		if m.since.IsZero() {
			m.since = now
		}
		m.lastLog = now
		m.lastEmail = now
		m.replayStart, m.conflictsStart = m.mirror.MirrorOutageCounts()
		m.alert(now, true)
		return
	}
	if degraded || syncing || replaying || !usable {
		if now.Sub(m.lastLog) >= 15*time.Minute {
			m.lastLog = now
			m.alert(now, false)
		}
		if m.alertsEnabled && now.Sub(m.lastEmail) >= m.repeat {
			m.lastEmail = now
			m.send("database_error", map[string]string{
				"since": m.since.Format(time.RFC3339),
				"error": "remote database is unreachable; using the local SQLite mirror",
			})
		}
		return
	}
	m.recover(now)
}

func (m *databaseMirrorMonitor) alert(now time.Time, initial bool) {
	message := "Database degraded: the remote database is unreachable (remote connection failed); running from the local SQLite mirror. Fix the remote database now: writes are kept locally and synced when it returns."
	if m.log != nil {
		m.log("error", message, "since", m.since.Format(time.RFC3339), "error", "remote connection failed")
	}
	if m.stderr != nil {
		_, _ = fmt.Fprintln(m.stderr, "ERROR: "+message)
	}
	if initial {
		m.audit.Log(audit.Entry{
			Event:    "database.degraded",
			Severity: audit.SeverityError,
			Result:   audit.ResultFailure,
			Reason:   "remote database is unreachable; serving from local SQLite mirror",
			Details: map[string]any{
				"error": "remote connection failed",
				"since": m.since.Format(time.RFC3339),
			},
		})
	}
	if initial && m.alertsEnabled {
		m.send("database_error", map[string]string{
			"since": m.since.Format(time.RFC3339),
			"error": "remote connection failed; using the local SQLite mirror",
		})
	}
}

func (m *databaseMirrorMonitor) emitConflicts(now time.Time) {
	conflicts, err := m.mirror.DrainMirrorConflicts()
	if err != nil {
		if m.log != nil {
			m.log("error", "Read database mirror conflicts failed", "error", err.Error())
		}
		return
	}
	var acknowledged []int64
	for _, conflict := range conflicts {
		acknowledged = append(acknowledged, conflict.ID)
		fields := []string{
			"table", conflict.Table,
			"row_key", conflict.RowKey,
			"local_updated_at", conflict.LocalUpdatedAt,
			"remote_updated_at", conflict.RemoteUpdatedAt,
		}
		if m.log != nil {
			m.log("warn", "Database mirror sync conflict", fields...)
		}
		m.audit.Log(audit.Entry{
			Time:     now.Format("2006-01-02T15:04:05.000Z07:00"),
			Event:    "database.sync_conflict",
			Severity: audit.SeverityWarn,
			Result:   audit.ResultFailure,
			Details: map[string]any{
				"table":             conflict.Table,
				"row_key":           conflict.RowKey,
				"local_updated_at":  conflict.LocalUpdatedAt,
				"remote_updated_at": conflict.RemoteUpdatedAt,
			},
		})
	}
	if err := m.mirror.AcknowledgeMirrorConflicts(acknowledged); err != nil && m.log != nil {
		m.log("error", "Acknowledge database mirror conflicts failed", "error", err.Error())
	}
}

func (m *databaseMirrorMonitor) recover(now time.Time) {
	duration := now.Sub(m.since).Round(time.Second)
	replayed := m.mirror.MirrorReplayCount() - m.replayStart
	conflicts := m.mirror.ConflictCount() - m.conflictsStart
	durationText := duration.String()
	if m.log != nil {
		m.log("info", "Database connection recovered, mirror synced",
			"duration", durationText,
			"replayed_writes", fmt.Sprint(replayed),
			"conflicts", fmt.Sprint(conflicts),
		)
	}
	m.audit.Log(audit.Entry{
		Time:     now.Format("2006-01-02T15:04:05.000Z07:00"),
		Event:    "database.recovered",
		Severity: audit.SeverityInfo,
		Result:   audit.ResultSuccess,
		Details: map[string]any{
			"duration":        durationText,
			"replayed_writes": replayed,
			"conflicts":       conflicts,
		},
	})
	if m.alertsEnabled {
		m.send("database_recovered", map[string]string{
			"since":     m.since.Format(time.RFC3339),
			"duration":  durationText,
			"replayed":  fmt.Sprint(replayed),
			"conflicts": fmt.Sprint(conflicts),
		})
	}
	m.active = false
}

func (m *databaseMirrorMonitor) send(template string, vars map[string]string) {
	if m.mailer == nil || !m.mailer.Enabled() || m.operatorEmail == "" {
		return
	}
	if err := m.mailer.Send(m.operatorEmail, template, vars); err != nil && m.log != nil {
		m.log("warn", "Database mirror notification failed", "template", template, "error", task.SanitizeDatabaseError(err.Error()))
	}
}
