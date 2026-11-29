package database

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"time"

	"github.com/apimgr/cairnbin/src/metric"
)

// instrumentedSQLDB records SQL calls while preserving database/sql pool
// behavior. Query text is parsed only for low-cardinality operation/table
// labels; neither SQL text nor parameter values leave this package.
type instrumentedSQLDB struct {
	*sql.DB
	driver string
}

var databaseObjectNames = map[string]struct{}{
	"api_tokens": {}, "app_secrets": {}, "audit_log": {}, "backups": {}, "owners": {}, "pastes": {}, "rate_limits": {},
	"scheduler_history": {}, "scheduler_tasks": {}, "security_keypair": {}, "security_reports": {}, "server_state": {},
	"idx_api_tokens_active": {}, "idx_api_tokens_hash": {}, "idx_api_tokens_owner": {}, "idx_api_tokens_owner_name": {},
	"idx_api_tokens_owner_primary": {}, "idx_api_tokens_prefix": {}, "idx_api_tokens_public_id": {}, "idx_api_tokens_resource": {},
	"idx_audit_actor_ip": {}, "idx_audit_category": {}, "idx_audit_target": {}, "idx_audit_timestamp": {}, "idx_backups_created": {},
	"idx_pastes_burn_after": {}, "idx_pastes_created_at": {}, "idx_pastes_expires_at": {}, "idx_pastes_visibility": {},
	"idx_rate_limits_window": {}, "idx_sched_history_started": {}, "idx_sched_history_task": {}, "idx_secreports_created": {},
	"idx_secreports_status": {},
}

// databaseObjectName is the single SQLite/libSQL table and index name mapping
// required by AI.md. Remote objects receive the srv_ prefix; SQLite names stay
// canonical and unprefixed.
func databaseObjectName(name, driver string) string {
	if driver != "libsql" {
		return name
	}
	if _, ok := databaseObjectNames[name]; !ok {
		return name
	}
	return "srv_" + name
}

// rewriteDatabaseIdentifiers applies databaseObjectName to SQL identifiers,
// while leaving string literals and comments untouched.
func rewriteDatabaseIdentifiers(query, driver string) string {
	if driver != "libsql" || query == "" {
		return query
	}
	var out strings.Builder
	out.Grow(len(query) + 32)
	for i := 0; i < len(query); {
		if query[i] == '\'' {
			start := i
			i++
			for i < len(query) {
				if query[i] == '\'' {
					i++
					if i < len(query) && query[i] == '\'' {
						i++
						continue
					}
					break
				}
				i++
			}
			out.WriteString(query[start:i])
			continue
		}
		if i+1 < len(query) && query[i:i+2] == "--" {
			start := i
			for i < len(query) && query[i] != '\n' {
				i++
			}
			out.WriteString(query[start:i])
			continue
		}
		if i+1 < len(query) && query[i:i+2] == "/*" {
			start := i
			i += 2
			for i+1 < len(query) && query[i:i+2] != "*/" {
				i++
			}
			if i+1 < len(query) {
				i += 2
			}
			out.WriteString(query[start:i])
			continue
		}
		if query[i] == '"' || query[i] == '`' || query[i] == '[' {
			start := i
			close := query[i]
			if close == '[' {
				close = ']'
			}
			i++
			nameStart := i
			for i < len(query) && query[i] != close {
				i++
			}
			nameEnd := i
			if i < len(query) {
				i++
			}
			out.WriteByte(query[start])
			out.WriteString(databaseObjectName(query[nameStart:nameEnd], driver))
			if nameEnd < len(query) {
				out.WriteByte(close)
			}
			continue
		}
		if isSQLIdentifierStart(query[i]) {
			start := i
			i++
			for i < len(query) && isSQLIdentifierPart(query[i]) {
				i++
			}
			out.WriteString(databaseObjectName(query[start:i], driver))
			continue
		}
		out.WriteByte(query[i])
		i++
	}
	return out.String()
}

func isSQLIdentifierStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isSQLIdentifierPart(c byte) bool {
	return isSQLIdentifierStart(c) || (c >= '0' && c <= '9') || c == '$'
}

func (db *instrumentedSQLDB) record(query string, started time.Time, err error) {
	stats := db.Stats()
	metric.RecordDBOperation(query, time.Since(started), err, stats.OpenConnections, stats.InUse)
}

func (db *instrumentedSQLDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	started := time.Now()
	query = rewriteDatabaseIdentifiers(query, db.driver)
	result, err := db.DB.ExecContext(ctx, query, args...)
	db.record(query, started, err)
	return result, err
}

func (db *instrumentedSQLDB) QueryContext(ctx context.Context, query string, args ...any) (*instrumentedSQLRows, error) {
	started := time.Now()
	query = rewriteDatabaseIdentifiers(query, db.driver)
	rows, err := db.DB.QueryContext(ctx, query, args...)
	if err != nil {
		db.record(query, started, err)
		return nil, err
	}
	return &instrumentedSQLRows{Rows: rows, db: db, query: query, started: started}, nil
}

func (db *instrumentedSQLDB) QueryRowContext(ctx context.Context, query string, args ...any) *instrumentedSQLRow {
	query = rewriteDatabaseIdentifiers(query, db.driver)
	return &instrumentedSQLRow{Row: db.DB.QueryRowContext(ctx, query, args...), db: db, query: query, started: time.Now()}
}

func (db *instrumentedSQLDB) BeginTx(ctx context.Context, opts *sql.TxOptions) (*instrumentedSQLTx, error) {
	tx, err := db.DB.BeginTx(ctx, opts)
	if err != nil {
		db.record("BEGIN", time.Now(), err)
		return nil, err
	}
	return &instrumentedSQLTx{Tx: tx, db: db}, nil
}

type instrumentedSQLTx struct {
	*sql.Tx
	db *instrumentedSQLDB
}

func (tx *instrumentedSQLTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	started := time.Now()
	query = rewriteDatabaseIdentifiers(query, tx.db.driver)
	result, err := tx.Tx.ExecContext(ctx, query, args...)
	tx.db.record(query, started, err)
	return result, err
}

func (tx *instrumentedSQLTx) QueryContext(ctx context.Context, query string, args ...any) (*instrumentedSQLRows, error) {
	started := time.Now()
	query = rewriteDatabaseIdentifiers(query, tx.db.driver)
	rows, err := tx.Tx.QueryContext(ctx, query, args...)
	if err != nil {
		tx.db.record(query, started, err)
		return nil, err
	}
	return &instrumentedSQLRows{Rows: rows, db: tx.db, query: query, started: started}, nil
}

func (tx *instrumentedSQLTx) QueryRowContext(ctx context.Context, query string, args ...any) *instrumentedSQLRow {
	query = rewriteDatabaseIdentifiers(query, tx.db.driver)
	return &instrumentedSQLRow{Row: tx.Tx.QueryRowContext(ctx, query, args...), db: tx.db, query: query, started: time.Now()}
}

type instrumentedSQLRows struct {
	*sql.Rows
	db      *instrumentedSQLDB
	query   string
	started time.Time
	record  sync.Once
}

func (rows *instrumentedSQLRows) Close() error {
	err := rows.Rows.Close()
	if err == nil {
		err = rows.Err()
	}
	rows.record.Do(func() { rows.db.record(rows.query, rows.started, err) })
	return err
}

type instrumentedSQLRow struct {
	*sql.Row
	db      *instrumentedSQLDB
	query   string
	started time.Time
}

func (row *instrumentedSQLRow) Scan(dest ...any) error {
	err := row.Row.Scan(dest...)
	row.db.record(row.query, row.started, err)
	return err
}
