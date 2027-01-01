package database

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// ConnectionProbe runs the scheduled database integrity and schema checks.
type ConnectionProbe interface {
	CheckConnection(context.Context) error
}

// ConnectionHealthProbe runs the bounded read and write connection checks
// used by the cached health response.
type ConnectionHealthProbe interface {
	CheckHealth(context.Context) error
}

// DatabaseAnomaly reports a sticky integrity or engine-code failure that
// requires the server's database maintenance mode.
func (s *SQLiteDB) DatabaseAnomaly() error {
	if failure := s.databaseAnomaly.Load(); failure != nil {
		return failure.err
	}
	return nil
}

// CheckHealth performs bounded trivial queries on the database read and write
// handles without running the scheduled integrity scan.
func (s *SQLiteDB) CheckHealth(parent context.Context) error {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	if anomaly := s.databaseAnomaly.Load(); anomaly != nil {
		return anomaly.err
	}
	if failure := s.schemaErr.Load(); failure != nil {
		return failure.err
	}
	for _, handle := range []*instrumentedSQLDB{s.db, s.readDB} {
		if handle == nil {
			return fmt.Errorf("database handle is unavailable")
		}
		var one int
		if err := handle.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil {
			return fmt.Errorf("database health probe: %w", err)
		}
		if one != 1 {
			return fmt.Errorf("database health probe returned an unexpected value")
		}
	}
	return nil
}

func (s *SQLiteDB) CheckConnection(parent context.Context) error {
	if anomaly := s.databaseAnomaly.Load(); anomaly != nil {
		if err := s.checkDatabaseIntegrity(parent); err != nil {
			return err
		}
		s.databaseAnomaly.CompareAndSwap(anomaly, nil)
	}
	if failure := s.schemaErr.Load(); failure != nil {
		return fmt.Errorf("database schema initialization failed: %w", failure.err)
	}
	if !s.schemaReady.Load() {
		return fmt.Errorf("database schema initialization is pending")
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("write ping: %w", err)
	}
	if err := s.readDB.PingContext(ctx); err != nil {
		return fmt.Errorf("read ping: %w", err)
	}
	var one int
	if err := s.readDB.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil {
		return fmt.Errorf("read probe: %w", err)
	}
	if err := s.checkDatabaseIntegrity(ctx); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE pastes SET id = id WHERE 1 = 0"); err != nil {
		return fmt.Errorf("write probe: %w", err)
	}
	return nil
}

var requiredSchemaColumns = map[string][]string{
	"pastes":                    {"id", "owner_id", "title", "author", "author_email", "author_url", "content", "language", "content_type", "visibility", "expires_at", "burn_after", "delete_token_hash", "views", "created_at", "updated_at"},
	"ip_blocks":                 {"ip", "reason", "blocked_at", "expires_at", "offense_count"},
	"scheduler_tasks":           {"id", "name", "schedule", "last_run", "last_status", "last_error", "next_run", "run_count", "fail_count", "enabled", "locked_by", "locked_at"},
	"scheduler_history":         {"id", "task_id", "started_at", "finished_at", "status", "error", "duration_ms"},
	"app_secrets":               {"key", "value", "created_at", "updated_at"},
	"server_state":              {"key", "value", "updated_at"},
	"rate_limits":               {"key", "count", "prev_count", "window_start", "updated_at"},
	"audit_log":                 {"id", "timestamp", "level", "category", "action", "actor_ip", "target_type", "target_id", "details", "success"},
	"backups":                   {"id", "filename", "filepath", "size_bytes", "type", "created_at", "checksum", "notes"},
	"api_tokens":                {"id", "public_id", "owner_id", "kind", "scope", "name", "token_hash", "token_prefix", "token_suffix", "token_enc", "resource_type", "resource_id", "created_at", "expires_at", "last_used_at", "revoked_at", "revoked_reason", "rotated_at"},
	"owners":                    {"id", "created_at", "last_seen_at", "default_visibility"},
	"token_view_nonces":         {"nonce", "expires_at"},
	"security_reports":          {"tracking_id", "id_window", "status", "severity", "component", "encrypted_body", "contact_enc", "researcher_language", "cve_requested", "enc_method", "credit_preference", "credit_name", "token_hash", "maintainer_comment", "disclosure_days", "disclosure_date", "cve_id", "created_at", "updated_at", "disclosed_at", "closed_at", "token_last_used"},
	"security_thanks":           {"tracking_id", "credit", "handle", "visible", "severity", "disclosed_on", "component"},
	"security_pgp_key_metadata": {"id", "fingerprint", "created_at", "expires_at", "last_rotated_at", "keyservers_published", "revoked"},
}

func (s *SQLiteDB) checkDatabaseIntegrity(ctx context.Context) error {
	if normalizeDriver(s.driver) == "mysql" {
		if err := checkMySQLTables(ctx, s.readDB, s.driver); err != nil {
			return s.markDatabaseAnomaly(err)
		}
		return s.checkRequiredSchema(ctx)
	}
	if normalizeDriver(s.driver) == "sqlserver" {
		if _, err := s.readDB.ExecContext(ctx, "DBCC CHECKDB"); err != nil {
			return s.markDatabaseAnomaly(fmt.Errorf("database integrity check failed: %w", err))
		}
		return s.checkRequiredSchema(ctx)
	}
	if normalizeDriver(s.driver) == "pgx" {
		return s.checkRequiredSchema(ctx)
	}
	var integrity string
	if err := s.readDB.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return s.markDatabaseAnomaly(fmt.Errorf("database integrity check failed: %w", err))
	}
	if !strings.EqualFold(strings.TrimSpace(integrity), "ok") {
		return s.markDatabaseAnomaly(fmt.Errorf("database integrity check failed"))
	}
	rows, err := s.readDB.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return s.markDatabaseAnomaly(fmt.Errorf("database foreign-key check failed: %w", err))
	}
	if rows.Next() {
		_ = rows.Close()
		return s.markDatabaseAnomaly(fmt.Errorf("database foreign-key check failed"))
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return s.markDatabaseAnomaly(fmt.Errorf("database foreign-key check failed: %w", err))
	}
	if err := rows.Close(); err != nil {
		return s.markDatabaseAnomaly(fmt.Errorf("database foreign-key check failed: %w", err))
	}
	return s.checkRequiredSchema(ctx)
}

func (s *SQLiteDB) checkRequiredSchema(ctx context.Context) error {
	for table, required := range requiredSchemaColumns {
		columns, err := sqliteTableColumns(ctx, s.readDB.DB, table, s.driver)
		if err != nil {
			return s.markDatabaseAnomaly(fmt.Errorf("database schema check failed for %s: %w", table, err))
		}
		for _, column := range required {
			if !columns[column] {
				return s.markDatabaseAnomaly(fmt.Errorf("database schema check failed for %s: required column is missing", table))
			}
		}
	}
	return nil
}

func checkMySQLTables(ctx context.Context, db *instrumentedSQLDB, driver string) (retErr error) {
	tables := make([]string, 0, len(requiredSchemaColumns))
	for table := range requiredSchemaColumns {
		tables = append(tables, "`"+databaseObjectName(table, driver)+"`")
	}
	query := "CHECK TABLE " + strings.Join(tables, ",")
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("database integrity check failed: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("database integrity check failed while closing result: %w", closeErr)
		}
	}()
	for rows.Next() {
		var table, operation, messageType, message string
		if err := rows.Scan(&table, &operation, &messageType, &message); err != nil {
			return fmt.Errorf("database integrity check failed: %w", err)
		}
		if !strings.EqualFold(messageType, "status") || (!strings.EqualFold(message, "OK") && !strings.EqualFold(message, "Table is already up to date")) {
			return fmt.Errorf("database integrity check failed for table %s", table)
		}
	}
	return rows.Err()
}

func (s *SQLiteDB) markDatabaseAnomaly(err error) error {
	if err != nil {
		s.databaseAnomaly.CompareAndSwap(nil, &schemaFailure{err: err})
	}
	return err
}
