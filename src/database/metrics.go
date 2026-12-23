package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apimgr/cairnbin/src/metric"
)

// instrumentedSQLDB records SQL calls while preserving database/sql pool
// behavior. Query text is parsed only for low-cardinality operation/table
// labels; neither SQL text nor parameter values leave this package.
type instrumentedSQLDB struct {
	*sql.DB
	driver      string
	retryWrites bool
	anomaly     *atomic.Pointer[schemaFailure]
}

func schemaWrite(ctx context.Context, db *sql.DB, driver string, fn func(*instrumentedSQLTx) error) error {
	handle := &instrumentedSQLDB{DB: db, driver: driver}
	return handle.WriteWithTimeout(ctx, dbMigrationTimeout, fn)
}

func schemaExec(ctx context.Context, db *sql.DB, driver, statement string, args ...any) error {
	statement = adaptSchemaStatement(statement, driver)
	return schemaWrite(ctx, db, driver, func(tx *instrumentedSQLTx) error {
		_, err := tx.ExecContext(ctx, statement, args...)
		return err
	})
}

var databaseObjectNames = map[string]struct{}{
	"api_tokens": {}, "app_secrets": {}, "audit_log": {}, "backups": {}, "ip_blocks": {}, "owners": {}, "pastes": {}, "rate_limits": {},
	"scheduler_history": {}, "scheduler_tasks": {}, "security_keypair": {}, "security_pgp_key_metadata": {}, "security_reports": {}, "server_state": {},
	"security_thanks": {}, "token_view_nonces": {},
	"idx_api_tokens_active": {}, "idx_api_tokens_hash": {}, "idx_api_tokens_owner": {}, "idx_api_tokens_owner_name": {},
	"idx_api_tokens_owner_primary": {}, "idx_api_tokens_primary": {}, "idx_api_tokens_prefix": {}, "idx_api_tokens_public_id": {}, "idx_api_tokens_resource": {},
	"idx_audit_actor_ip": {}, "idx_audit_category": {}, "idx_audit_target": {}, "idx_audit_timestamp": {}, "idx_backups_created": {},
	"idx_pastes_burn_after": {}, "idx_pastes_created_at": {}, "idx_pastes_expires_at": {}, "idx_pastes_visibility": {},
	"idx_rate_limits_window": {}, "idx_sched_history_started": {}, "idx_sched_history_task": {}, "idx_secreports_created": {},
	"idx_secreports_status": {}, "idx_ip_blocks_expires_at": {}, "idx_token_view_nonces_expiry": {},
	"trg_api_tokens_public_id": {},
}

// databaseObjectName maps canonical server object names to the shared remote
// namespace. SQLite objects stay canonical and unprefixed.
func databaseObjectName(name, driver string) string {
	if !isRemoteDriver(driver) {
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
	if !isRemoteDriver(driver) || query == "" {
		return query
	}
	query = adaptSQLDialect(query, driver)
	var out strings.Builder
	out.Grow(len(query) + 32)
	previousIdentifier := ""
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
			identifier := query[start:i]
			identifierDriver := normalizeDriver(driver)
			if (identifierDriver == "mysql" || identifierDriver == "sqlserver") && strings.EqualFold(identifier, "key") && !mysqlKeyKeyword(previousIdentifier) {
				out.WriteString(quoteIdentifierForDriver(identifier, driver))
			} else {
				out.WriteString(databaseObjectName(identifier, driver))
			}
			previousIdentifier = identifier
			continue
		}
		out.WriteByte(query[i])
		i++
	}
	return bindParameters(out.String(), driver)
}

func mysqlKeyKeyword(previous string) bool {
	switch strings.ToUpper(previous) {
	case "DUPLICATE", "FOREIGN", "PRIMARY", "UNIQUE":
		return true
	default:
		return false
	}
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
	query, args = rewriteDatabaseQuery(query, db.driver, args)
	if isDatabaseMutation(query) {
		if err := db.writeGate(); err != nil {
			return nil, err
		}
	}
	var result sql.Result
	var err error
	if db.retryWrites && isWriteStatement(query) {
		err = db.Write(ctx, func(tx *instrumentedSQLTx) error {
			var execErr error
			result, execErr = tx.ExecContext(ctx, query, args...)
			return execErr
		})
	} else {
		result, err = db.DB.ExecContext(ctx, query, args...)
	}
	db.record(query, started, err)
	db.recordAnomaly(err)
	return result, err
}

func (db *instrumentedSQLDB) writeGate() error {
	if db.anomaly != nil {
		if failure := db.anomaly.Load(); failure != nil {
			return fmt.Errorf("database is in maintenance mode: %w", failure.err)
		}
	}
	return nil
}

func (db *instrumentedSQLDB) recordAnomaly(err error) {
	if err == nil || db.anomaly == nil {
		return
	}
	if isRemoteDriver(db.driver) {
		if isCriticalRemoteDatabaseError(err, db.driver) {
			db.anomaly.CompareAndSwap(nil, &schemaFailure{err: errors.New("database engine reported a critical integrity error")})
		}
		return
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		code := coded.Code() & 0xff
		if code == 10 || code == 11 || code == 26 {
			db.anomaly.CompareAndSwap(nil, &schemaFailure{err: fmt.Errorf("database engine reported critical result code %d", code)})
		}
	}
}

func isWriteStatement(query string) bool {
	fields := strings.Fields(strings.ToUpper(strings.TrimSpace(query)))
	if len(fields) == 0 {
		return false
	}
	switch fields[0] {
	case "INSERT", "UPDATE", "DELETE", "REPLACE", "MERGE":
		return true
	default:
		return false
	}
}

func isDatabaseMutation(query string) bool {
	fields := strings.Fields(strings.ToUpper(strings.TrimSpace(query)))
	if len(fields) == 0 {
		return false
	}
	switch fields[0] {
	case "INSERT", "UPDATE", "DELETE", "REPLACE", "MERGE", "CREATE", "ALTER", "DROP", "REINDEX":
		return true
	default:
		return false
	}
}

func (db *instrumentedSQLDB) Write(parent context.Context, fn func(*instrumentedSQLTx) error) error {
	return db.WriteWithTimeout(parent, 10*time.Second, fn)
}

func (db *instrumentedSQLDB) WriteWithTimeout(parent context.Context, timeout time.Duration, fn func(*instrumentedSQLTx) error) error {
	if err := db.writeGate(); err != nil {
		return err
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	var writeWait time.Duration
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		var tx *instrumentedSQLTx
		beginStarted := time.Now()
		if db.driver == "sqlite" {
			err = db.writeSQLiteTransaction(ctx, fn)
		} else {
			tx, err = db.BeginTx(ctx, nil)
			if err == nil {
				err = func() error {
					defer func() { _ = tx.Rollback() }()
					if callbackErr := fn(tx); callbackErr != nil {
						return callbackErr
					}
					return tx.Commit()
				}()
			}
		}
		writeWait += time.Since(beginStarted)
		if !isSQLiteBusy(err) {
			break
		}
		metric.RecordDBBusy()
		if attempt == 4 {
			break
		}
		wait := time.Duration(25<<attempt)*time.Millisecond + time.Duration(rand.Intn(25))*time.Millisecond
		writeWait += wait
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			err = ctx.Err()
			attempt = 5
		}
	}
	metric.RecordDBWriteWait(writeWait)
	db.recordAnomaly(err)
	if writeWait > time.Second {
		log.Printf("WARN db.busy wait_ms=%d caller=%s", writeWait.Milliseconds(), callerName())
	}
	return err
}

func (db *instrumentedSQLDB) writeSQLiteTransaction(ctx context.Context, fn func(*instrumentedSQLTx) error) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	tx := &instrumentedSQLTx{conn: conn, ctx: ctx, db: db}
	if _, err := tx.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func isSQLiteBusy(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToUpper(err.Error())
	return strings.Contains(message, "SQLITE_BUSY") || strings.Contains(message, "SQLITE_LOCKED") || strings.Contains(message, "DATABASE IS LOCKED")
}

func callerName() string {
	pcs := make([]uintptr, 16)
	count := runtime.Callers(2, pcs)
	frames := runtime.CallersFrames(pcs[:count])
	for {
		frame, more := frames.Next()
		if !strings.HasPrefix(frame.Function, "github.com/apimgr/cairnbin/src/database.") {
			return frame.Function
		}
		if !more {
			break
		}
	}
	return "database"
}

func (db *instrumentedSQLDB) QueryContext(ctx context.Context, query string, args ...any) (*instrumentedSQLRows, error) {
	started := time.Now()
	query, args = rewriteDatabaseQuery(query, db.driver, args)
	rows, err := db.DB.QueryContext(ctx, query, args...)
	if err != nil {
		db.record(query, started, err)
		db.recordAnomaly(err)
		return nil, err
	}
	return &instrumentedSQLRows{Rows: rows, db: db, query: query, started: started}, nil
}

func (db *instrumentedSQLDB) QueryRowContext(ctx context.Context, query string, args ...any) *instrumentedSQLRow {
	query, args = rewriteDatabaseQuery(query, db.driver, args)
	return &instrumentedSQLRow{Row: db.DB.QueryRowContext(ctx, query, args...), db: db, query: query, started: time.Now()}
}

func (db *instrumentedSQLDB) BeginTx(ctx context.Context, opts *sql.TxOptions) (*instrumentedSQLTx, error) {
	if err := db.writeGate(); err != nil {
		return nil, err
	}
	tx, err := db.DB.BeginTx(ctx, opts)
	if err != nil {
		db.record("BEGIN", time.Now(), err)
		db.recordAnomaly(err)
		return nil, err
	}
	return &instrumentedSQLTx{Tx: tx, db: db}, nil
}

type instrumentedSQLTx struct {
	*sql.Tx
	conn     *sql.Conn
	ctx      context.Context
	db       *instrumentedSQLDB
	finished bool
}

func (tx *instrumentedSQLTx) databaseDriver() string { return tx.db.driver }

func (tx *instrumentedSQLTx) Commit() error {
	if tx.conn == nil {
		err := tx.Tx.Commit()
		tx.db.recordAnomaly(err)
		return err
	}
	started := time.Now()
	ctx := tx.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	_, err := tx.conn.ExecContext(ctx, "COMMIT")
	tx.db.record("COMMIT", started, err)
	tx.db.recordAnomaly(err)
	tx.finished = err == nil
	return err
}

func (tx *instrumentedSQLTx) Rollback() error {
	if tx.conn == nil {
		return tx.Tx.Rollback()
	}
	if tx.finished {
		return nil
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := tx.conn.ExecContext(ctx, "ROLLBACK")
	tx.db.record("ROLLBACK", started, err)
	tx.finished = err == nil
	return err
}

func (tx *instrumentedSQLTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	started := time.Now()
	query, args = rewriteDatabaseQuery(query, tx.db.driver, args)
	return tx.execContext(ctx, started, query, args...)
}

func (tx *instrumentedSQLTx) ExecContextRawIdentifiers(ctx context.Context, query string, args ...any) (sql.Result, error) {
	started := time.Now()
	return tx.execContext(ctx, started, query, args...)
}

func (tx *instrumentedSQLTx) execContext(ctx context.Context, started time.Time, query string, args ...any) (sql.Result, error) {
	if isDatabaseMutation(query) {
		if err := tx.db.writeGate(); err != nil {
			return nil, err
		}
	}
	var result sql.Result
	var err error
	if tx.conn != nil {
		result, err = tx.conn.ExecContext(ctx, query, args...)
	} else {
		result, err = tx.Tx.ExecContext(ctx, query, args...)
	}
	tx.db.record(query, started, err)
	tx.db.recordAnomaly(err)
	return result, err
}

func (tx *instrumentedSQLTx) QueryContext(ctx context.Context, query string, args ...any) (*instrumentedSQLRows, error) {
	started := time.Now()
	query, args = rewriteDatabaseQuery(query, tx.db.driver, args)
	var rows *sql.Rows
	var err error
	if tx.conn != nil {
		rows, err = tx.conn.QueryContext(ctx, query, args...)
	} else {
		rows, err = tx.Tx.QueryContext(ctx, query, args...)
	}
	if err != nil {
		tx.db.record(query, started, err)
		tx.db.recordAnomaly(err)
		return nil, err
	}
	return &instrumentedSQLRows{Rows: rows, db: tx.db, query: query, started: started}, nil
}

func (tx *instrumentedSQLTx) QueryRowContext(ctx context.Context, query string, args ...any) *instrumentedSQLRow {
	query, args = rewriteDatabaseQuery(query, tx.db.driver, args)
	var row *sql.Row
	if tx.conn != nil {
		row = tx.conn.QueryRowContext(ctx, query, args...)
	} else {
		row = tx.Tx.QueryRowContext(ctx, query, args...)
	}
	return &instrumentedSQLRow{Row: row, db: tx.db, query: query, started: time.Now()}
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
	rows.db.recordAnomaly(err)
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
	row.db.recordAnomaly(err)
	return err
}
