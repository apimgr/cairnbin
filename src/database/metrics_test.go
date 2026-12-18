package database

import (
	"path/filepath"
	"testing"

	"github.com/apimgr/cairnbin/src/metric"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestInstrumentedSQLDBRecordsQueriesAndPoolStats(t *testing.T) {
	db, err := newSQLiteDB(filepath.Join(t.TempDir(), "metrics.db"), DefaultPool())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	queries := metric.DBQueriesTotal.WithLabelValues("select", "unknown")
	before := testutil.ToFloat64(queries)
	var value int
	if err := db.db.QueryRowContext(t.Context(), "SELECT 1").Scan(&value); err != nil {
		t.Fatal(err)
	}
	if value != 1 {
		t.Fatalf("SELECT 1 = %d, want 1", value)
	}
	if got := testutil.ToFloat64(queries); got != before+1 {
		t.Errorf("select query metric = %v, want %v", got, before+1)
	}
	if testutil.ToFloat64(metric.DBConnectionsOpen) < 1 {
		t.Error("database connection pool metric should report an open connection")
	}
	queryErrors := metric.DBErrors.WithLabelValues("select", "other")
	errorBefore := testutil.ToFloat64(queryErrors)
	if err := db.db.QueryRowContext(t.Context(), "SELECT 1 FROM no_such_table").Scan(&value); err == nil {
		t.Fatal("query against a missing table unexpectedly succeeded")
	}
	if got := testutil.ToFloat64(queryErrors); got != errorBefore+1 {
		t.Errorf("database error metric = %v, want %v", got, errorBefore+1)
	}
}

func TestRewriteDatabaseIdentifiers(t *testing.T) {
	query := `SELECT id FROM pastes WHERE title='pastes' AND note="audit_log" /* rate_limits */ -- backups
AND owner_id IN (SELECT id FROM owners)`
	want := `SELECT id FROM srv_pastes WHERE title='pastes' AND note="srv_audit_log" /* rate_limits */ -- backups
AND owner_id IN (SELECT id FROM srv_owners)`
	if got := rewriteDatabaseIdentifiers(query, "libsql"); got != want {
		t.Fatalf("libSQL rewrite = %q, want %q", got, want)
	}
	if got := rewriteDatabaseIdentifiers(query, "sqlite"); got != query {
		t.Fatalf("SQLite rewrite changed query: %q", got)
	}
	index := "CREATE INDEX IF NOT EXISTS idx_pastes_created_at ON pastes(created_at)"
	if got, want := rewriteDatabaseIdentifiers(index, "libsql"), "CREATE INDEX IF NOT EXISTS srv_idx_pastes_created_at ON srv_pastes(created_at)"; got != want {
		t.Fatalf("libSQL index rewrite = %q, want %q", got, want)
	}
}

func TestRewriteMySQLKeyColumnWithoutQuotingKeyClauses(t *testing.T) {
	query := "CREATE TABLE app_secrets (key TEXT PRIMARY KEY, value TEXT); INSERT INTO server_state(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value"
	want := "CREATE TABLE srv_app_secrets (`key` VARCHAR(191) PRIMARY KEY, value TEXT); INSERT INTO srv_server_state(`key`,value) VALUES(?,?) ON CONFLICT(`key`) DO UPDATE SET value=excluded.value"
	if got := rewriteDatabaseIdentifiers(query, "mysql"); got != want {
		t.Fatalf("MySQL key column adaptation = %q, want %q", got, want)
	}
}

func TestRewriteMSSQLKeyColumn(t *testing.T) {
	query := "CREATE TABLE app_secrets (key TEXT PRIMARY KEY, value TEXT)"
	want := "CREATE TABLE srv_app_secrets ([key] TEXT PRIMARY KEY, value TEXT)"
	if got := rewriteDatabaseIdentifiers(query, "sqlserver"); got != want {
		t.Fatalf("SQL Server key column adaptation = %q, want %q", got, want)
	}
}
