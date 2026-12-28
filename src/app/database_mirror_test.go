package app

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/database"
)

func TestSecureDatabaseMirrorDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := secureDatabaseMirrorDirectory(dir); err != nil {
		t.Fatalf("secure mirror directory: %v", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Fatalf("mirror directory permissions = %#o, want 0700", got)
	}
}

type databaseMirrorStub struct {
	degraded  bool
	syncing   bool
	usable    bool
	replaying bool
	conflicts uint64
	replayed  uint64
	items     []database.MirrorConflict
}

func (m *databaseMirrorStub) MirrorStatus() (bool, bool, bool) {
	return m.degraded, m.syncing, m.usable
}

func (m *databaseMirrorStub) MirrorReplaying() bool                           { return m.replaying }
func (m *databaseMirrorStub) ConflictCount() uint64                           { return m.conflicts }
func (m *databaseMirrorStub) MirrorReplayCount() uint64                       { return m.replayed }
func (m *databaseMirrorStub) MirrorDegradedSince() time.Time                  { return time.Time{} }
func (m *databaseMirrorStub) MirrorOutageCounts() (uint64, uint64)            { return 0, 0 }
func (m *databaseMirrorStub) DrainMirrorConflicts() ([]database.MirrorConflict, error) {
	return append([]database.MirrorConflict(nil), m.items...), nil
}
func (m *databaseMirrorStub) AcknowledgeMirrorConflicts(ids []int64) error {
	acknowledged := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		acknowledged[id] = struct{}{}
	}
	remaining := m.items[:0]
	for _, item := range m.items {
		if _, ok := acknowledged[item.ID]; !ok {
			remaining = append(remaining, item)
		}
	}
	m.items = remaining
	return nil
}

type databaseMirrorMailer struct {
	calls []struct {
		name string
		vars map[string]string
	}
}

func (m *databaseMirrorMailer) Enabled() bool { return true }

func (m *databaseMirrorMailer) Send(_ string, name string, vars map[string]string) error {
	m.calls = append(m.calls, struct {
		name string
		vars map[string]string
	}{name: name, vars: vars})
	return nil
}

func TestDatabaseMirrorMonitorWaitsForFullSyncAndReportsLifecycle(t *testing.T) {
	start := time.Date(2026, 12, 4, 19, 0, 0, 0, time.UTC)
	mirror := &databaseMirrorStub{degraded: true, usable: true}
	mailer := &databaseMirrorMailer{}
	var stderr bytes.Buffer
	var logs []string
	monitor := &databaseMirrorMonitor{
		mirror: mirror, repeat: time.Hour, alertsEnabled: true,
		operatorEmail: "admin@example.test", mailer: mailer,
		log: func(level, message string, fields ...string) {
			logs = append(logs, fmt.Sprintf("%s:%s:%s", level, message, strings.Join(fields, ",")))
		},
		stderr: &stderr,
	}
	monitor.check(start)
	if len(mailer.calls) != 1 || mailer.calls[0].name != "database_error" {
		t.Fatalf("initial database notification = %#v, want database_error", mailer.calls)
	}
	if !strings.Contains(stderr.String(), "Database degraded") {
		t.Fatalf("stderr = %q, want degraded error", stderr.String())
	}

	mirror.degraded, mirror.syncing = false, true
	monitor.check(start.Add(2 * time.Minute))
	if len(mailer.calls) != 1 {
		t.Fatalf("database recovered during full sync: notifications = %#v", mailer.calls)
	}
	mirror.degraded, mirror.syncing = false, false
	mirror.replayed, mirror.conflicts = 7, 2
	monitor.check(start.Add(3 * time.Minute))
	if len(mailer.calls) != 2 || mailer.calls[1].name != "database_recovered" {
		t.Fatalf("recovery notifications = %#v, want database_recovered", mailer.calls)
	}
	if mailer.calls[1].vars["replayed"] != "7" || mailer.calls[1].vars["conflicts"] != "2" || mailer.calls[1].vars["since"] == "" {
		t.Fatalf("recovery variables = %#v, want replay and conflict counts", mailer.calls[1].vars)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "Database connection recovered, mirror synced") {
		t.Fatalf("logs = %v, want full-sync recovery", logs)
	}
}

func TestDatabaseMirrorMonitorAcknowledgesConflictsWhenAuditIsDisabled(t *testing.T) {
	mirror := &databaseMirrorStub{items: []database.MirrorConflict{{ID: 7, Table: "pastes", RowKey: "item"}}}
	var logged []string
	monitor := &databaseMirrorMonitor{
		mirror: mirror,
		log: func(level, message string, fields ...string) {
			logged = append(logged, level+":"+message)
		},
	}
	monitor.emitConflicts(time.Now().UTC())
	monitor.emitConflicts(time.Now().UTC())
	if len(logged) != 1 || len(mirror.items) != 0 {
		t.Fatalf("conflict logs = %v, remaining conflicts = %v; want one log and no queued conflicts", logged, mirror.items)
	}
}
