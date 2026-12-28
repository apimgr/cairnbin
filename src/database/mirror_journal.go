package database

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"syscall"
	"time"

	"github.com/apimgr/cairnbin/src/common/secretbox"
	"github.com/apimgr/cairnbin/src/model"
)

type mirrorJournalEntry struct {
	seq           int64
	table         string
	key           string
	op            string
	rowData       sql.NullString
	baseUpdatedAt sql.NullString
	baseRow       sql.NullString
}

type MirrorConflict struct {
	ID              int64
	Table           string
	RowKey          string
	LocalUpdatedAt  string
	RemoteUpdatedAt string
}

func (c *CachedDB) DrainMirrorConflicts() ([]MirrorConflict, error) {
	c.conflictMu.Lock()
	defer c.conflictMu.Unlock()
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	conflicts := make([]MirrorConflict, 0)
	rows, err := c.cache.db.QueryContext(ctx, `SELECT id,table_name,row_key,local_updated_at,remote_updated_at FROM mirror_conflicts ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("read mirror conflicts: %w", err)
	}
	for rows.Next() {
		var conflict MirrorConflict
		if err := rows.Scan(&conflict.ID, &conflict.Table, &conflict.RowKey, &conflict.LocalUpdatedAt, &conflict.RemoteUpdatedAt); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan mirror conflict: %w", err)
		}
		conflicts = append(conflicts, conflict)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate mirror conflicts: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close mirror conflict rows: %w", err)
	}
	return conflicts, nil
}

func (c *CachedDB) AcknowledgeMirrorConflicts(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	if _, err := c.cache.db.ExecContext(ctx, `DELETE FROM mirror_conflicts WHERE id IN (`+strings.TrimRight(strings.Repeat("?,", len(ids)), ",")+")", int64Args(ids)...); err != nil {
		return fmt.Errorf("acknowledge mirror conflicts: %w", err)
	}
	return nil
}

func int64Args(values []int64) []any {
	args := make([]any, len(values))
	for i, value := range values {
		args[i] = value
	}
	return args
}

func installMirrorJournalTriggers(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name NOT IN ('mirror_journal','mirror_conflicts','rate_limits','database_cache_state','cache_meta') ORDER BY name`)
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			_ = rows.Close()
			return err
		}
		tables = append(tables, table)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, table := range tables {
		columns, keys, err := tableColumnsAndPrimaryKey(ctx, sqlDBQueryAdapter{db: db}, table)
		if err != nil {
			return fmt.Errorf("inspect local mirror table %q: %w", table, err)
		}
		newRow := jsonObject("NEW", columns)
		oldRow := jsonObject("OLD", columns)
		newKey := jsonObject("NEW", keys)
		oldKey := jsonObject("OLD", keys)
		baseUpdatedNew := "NULL"
		baseUpdatedOld := "NULL"
		if hasColumn(columns, "updated_at") {
			baseUpdatedOld = `CAST(OLD."updated_at" AS TEXT)`
		}
		base := `COALESCE((SELECT value FROM database_cache_state WHERE key='mirror_degraded'),'0')='1' AND COALESCE((SELECT value FROM database_cache_state WHERE key='mirror_syncing'),'0')='0'`
		for _, trigger := range []struct{ suffix, event, rowKey, data, baseRow, baseTime string }{
			{"insert", "INSERT", newKey, newRow, "NULL", baseUpdatedNew},
			{"update", "UPDATE", newKey, newRow, oldRow, baseUpdatedOld},
			{"delete", "DELETE", oldKey, "NULL", oldRow, baseUpdatedOld},
		} {
			name := quoteIdentifier("mirror_journal_" + trigger.suffix + "_" + table)
			statement := `CREATE TRIGGER IF NOT EXISTS ` + name + ` AFTER ` + trigger.event + ` ON ` + quoteIdentifier(table) + ` WHEN ` + base + ` BEGIN INSERT INTO mirror_journal(table_name,row_key,op,row_data,base_updated_at,base_row,written_at) VALUES(` + quoteLiteral(table) + `,` + trigger.rowKey + `,` + quoteLiteral(trigger.suffix) + `,` + trigger.data + `,` + trigger.baseTime + `,` + trigger.baseRow + `,strftime('%Y-%m-%dT%H:%M:%fZ','now')); END`
			if _, err := db.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("create journal trigger for %q: %w", table, err)
			}
		}
	}
	return nil
}

func jsonObject(prefix string, columns []string) string {
	parts := make([]string, 0, len(columns)*2)
	for _, column := range columns {
		value := prefix + "." + quoteIdentifier(column)
		parts = append(parts, quoteLiteral(column), `json(CASE WHEN typeof(`+value+`)=`+quoteLiteral("blob")+` THEN '{"$blob":"'||hex(`+value+`)||'"}' ELSE json_quote(`+value+`) END)`)
	}
	return "json_object(" + strings.Join(parts, ",") + ")"
}

func quoteLiteral(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }

func (c *CachedDB) replayJournal() error {
	ctx, cancel := dbCtx(dbBulkTimeout)
	defer cancel()
	for {
		var entry mirrorJournalEntry
		err := c.cache.db.QueryRowContext(ctx, `SELECT seq,table_name,row_key,op,row_data,base_updated_at,base_row FROM mirror_journal ORDER BY seq LIMIT 1`).Scan(&entry.seq, &entry.table, &entry.key, &entry.op, &entry.rowData, &entry.baseUpdatedAt, &entry.baseRow)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		if err := c.replayJournalEntry(ctx, entry); err != nil {
			return err
		}
	}
}

func (c *CachedDB) replayJournalEntry(ctx context.Context, entry mirrorJournalEntry) error {
	table := remoteTableNameForDriver(entry.table, c.remote.driver)
	remoteTx, err := c.remote.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin mirror replay transaction: %w", err)
	}
	defer func() { _ = remoteTx.Rollback() }()
	remoteQuery := mirrorQueryAdapter{tx: remoteTx, driver: c.remote.driver}
	columns, primaryKey, err := tableColumnsAndPrimaryKey(ctx, remoteQuery, table)
	if err != nil {
		return fmt.Errorf("inspect remote table %q: %w", table, err)
	}
	var keyValues map[string]any
	if err := json.Unmarshal([]byte(entry.key), &keyValues); err != nil {
		return fmt.Errorf("decode mirror journal key for %q: %w", entry.table, err)
	}
	remoteRow, err := readRowByKey(ctx, remoteQuery, table, primaryKey, keyValues, columns)
	if err != nil {
		return err
	}
	var desiredRow map[string]any
	if entry.op != "delete" {
		if !entry.rowData.Valid || json.Unmarshal([]byte(entry.rowData.String), &desiredRow) != nil {
			return fmt.Errorf("decode mirror journal row for %q", entry.table)
		}
		if entry.table == "app_secrets" {
			plain, err := c.decryptMirrorSecret(desiredRow["value"])
			if err != nil {
				return fmt.Errorf("decrypt replayed app secret: %w", err)
			}
			desiredRow["value"] = plain
		}
	}
	alreadyApplied := entry.op == "delete" && remoteRow == nil
	if entry.op != "delete" && remoteRow != nil {
		encodedDesired, _ := json.Marshal(desiredRow)
		alreadyApplied = jsonRowsEqual(remoteRow, encodedDesired)
	}
	if alreadyApplied {
		if err := remoteTx.Rollback(); err != nil {
			return fmt.Errorf("finish already-applied mirror replay transaction: %w", err)
		}
		if err := c.removeJournalEntry(ctx, entry.seq); err != nil {
			return err
		}
		c.incrementMirrorCounter("mirror_replay_total")
		return nil
	}
	baseMatches := false
	if remoteRow == nil {
		baseMatches = entry.op == "insert"
	} else if hasColumn(columns, "updated_at") {
		baseMatches = entry.baseUpdatedAt.Valid && sameMirrorTimestamp(remoteRow["updated_at"], entry.baseUpdatedAt.String)
	} else if entry.baseRow.Valid {
		baseMatches = jsonRowsEqual(remoteRow, []byte(entry.baseRow.String))
	}
	if !baseMatches {
		localUpdatedAt := entry.baseUpdatedAt.String
		if entry.rowData.Valid {
			var local map[string]any
			if json.Unmarshal([]byte(entry.rowData.String), &local) == nil && local["updated_at"] != nil {
				localUpdatedAt = fmt.Sprint(local["updated_at"])
			}
		}
		conflict := MirrorConflict{Table: entry.table, RowKey: entry.key, LocalUpdatedAt: localUpdatedAt, RemoteUpdatedAt: valueOrEmpty(remoteRow, "updated_at")}
		if err := c.cache.Write(ctx, func(tx WriteTx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO mirror_conflicts(table_name,row_key,local_updated_at,remote_updated_at) VALUES(?,?,?,?)`, conflict.Table, conflict.RowKey, conflict.LocalUpdatedAt, conflict.RemoteUpdatedAt)
			return err
		}); err != nil {
			_ = remoteTx.Rollback()
			return fmt.Errorf("persist mirror replay conflict: %w", err)
		}
		c.incrementMirrorCounter("mirror_conflict_total")
		log.Printf("WARN: database.sync_conflict table=%s row_key=%s local_updated_at=%s remote_updated_at=%s", conflict.Table, conflict.RowKey, conflict.LocalUpdatedAt, conflict.RemoteUpdatedAt)
		if err := remoteTx.Rollback(); err != nil {
			return fmt.Errorf("finish conflicting mirror replay transaction: %w", err)
		}
		return c.removeJournalEntry(ctx, entry.seq)
	}
	if entry.op == "delete" {
		if err := deleteByKey(ctx, remoteTx, table, primaryKey, keyValues); err != nil {
			_ = remoteTx.Rollback()
			return err
		}
	} else {
		if err := upsertRow(ctx, remoteTx, table, columns, primaryKey, desiredRow); err != nil {
			_ = remoteTx.Rollback()
			return err
		}
	}
	if err := remoteTx.Commit(); err != nil {
		return fmt.Errorf("commit mirror replay transaction: %w", err)
	}
	if err := c.removeJournalEntry(ctx, entry.seq); err != nil {
		return err
	}
	c.incrementMirrorCounter("mirror_replay_total")
	return nil
}

func sameMirrorTimestamp(value any, expected string) bool {
	parse := func(raw string) (time.Time, bool) {
		for _, layout := range []string{
			time.RFC3339Nano,
			"2006-01-02 15:04:05.999999999-07:00",
			"2006-01-02 15:04:05.999999999",
			"2006-01-02 15:04:05",
		} {
			parsed, err := time.Parse(layout, raw)
			if err == nil {
				return parsed, true
			}
		}
		return time.Time{}, false
	}
	remote, ok := value.(time.Time)
	if !ok {
		parsed, parsedOK := parse(fmt.Sprint(value))
		if !parsedOK {
			return fmt.Sprint(value) == expected
		}
		remote = parsed
	}
	local, ok := parse(expected)
	return ok && remote.Equal(local)
}

func (c *CachedDB) removeJournalEntry(ctx context.Context, seq int64) error {
	_, err := c.cache.db.ExecContext(ctx, `DELETE FROM mirror_journal WHERE seq = ?`, seq)
	return err
}

type mirrorColumn struct {
	name string
	pkey int
}

type mirrorQueryer interface {
	QueryContext(context.Context, string, ...any) (mirrorRows, error)
	QueryRowContext(context.Context, string, ...any) mirrorRow
}

type mirrorRows interface {
	Close() error
	Next() bool
	Scan(...any) error
	Err() error
}

type mirrorQueryAdapter struct {
	tx     *instrumentedSQLTx
	driver string
}

type sqlDBQueryAdapter struct {
	db     *sql.DB
	driver string
}

type sqlTxQueryAdapter struct {
	tx     *sql.Tx
	driver string
}

func (q sqlDBQueryAdapter) QueryContext(ctx context.Context, query string, args ...any) (mirrorRows, error) {
	return q.db.QueryContext(ctx, query, args...)
}

func (q sqlDBQueryAdapter) QueryRowContext(ctx context.Context, query string, args ...any) mirrorRow {
	return q.db.QueryRowContext(ctx, query, args...)
}

func (q sqlTxQueryAdapter) QueryContext(ctx context.Context, query string, args ...any) (mirrorRows, error) {
	return q.tx.QueryContext(ctx, query, args...)
}

func (q sqlTxQueryAdapter) QueryRowContext(ctx context.Context, query string, args ...any) mirrorRow {
	return q.tx.QueryRowContext(ctx, query, args...)
}

func (q mirrorQueryAdapter) QueryContext(ctx context.Context, query string, args ...any) (mirrorRows, error) {
	return q.tx.QueryContext(ctx, query, args...)
}

func (q mirrorQueryAdapter) QueryRowContext(ctx context.Context, query string, args ...any) mirrorRow {
	return q.tx.QueryRowContext(ctx, query, args...)
}

type mirrorRow interface {
	Scan(...any) error
}

type mirrorExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func tableColumnsAndPrimaryKey(ctx context.Context, db mirrorQueryer, table string) ([]string, []string, error) {
	driver := mirrorQueryDriver(db)
	if isRemoteDriver(driver) && normalizeDriver(driver) != "libsql" {
		query := `SELECT c.column_name, COALESCE(k.ordinal_position, 0)
			FROM information_schema.columns c
			LEFT JOIN information_schema.key_column_usage k ON k.table_name = c.table_name
				AND k.table_schema = c.table_schema AND k.column_name = c.column_name AND k.constraint_name IN
				(SELECT constraint_name FROM information_schema.table_constraints WHERE table_name = c.table_name AND table_schema = c.table_schema AND constraint_type = 'PRIMARY KEY')
			WHERE c.table_name = ?`
			if normalizeDriver(driver) == "pgx" {
				query += ` AND c.table_schema = current_schema()`
			}
			if normalizeDriver(driver) == "sqlserver" {
				query += ` AND c.table_schema = 'dbo'`
			} else if normalizeDriver(driver) == "mysql" {
				query += ` AND c.table_schema = DATABASE()`
			}
			rows, err := db.QueryContext(ctx, rewriteDatabaseIdentifiers(query, driver), table)
			if err != nil {
				return nil, nil, err
			}
			defer func() { _ = rows.Close() }()
			var columns, keys []string
			keyOrder := make(map[int]string)
			for rows.Next() {
				var name string
				var order int
				if err := rows.Scan(&name, &order); err != nil {
					return nil, nil, err
				}
				columns = append(columns, name)
				if order > 0 {
					keyOrder[order] = name
				}
			}
			if err := rows.Err(); err != nil {
				return nil, nil, err
			}
			for i := 1; i <= len(keyOrder); i++ {
				if name, ok := keyOrder[i]; ok {
					keys = append(keys, name)
				}
			}
			if len(keys) == 0 {
				return nil, nil, fmt.Errorf("table has no primary key")
			}
			return columns, keys, nil
	}
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(`+quoteIdentifier(table)+`)`)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	var cols []mirrorColumn
	for rows.Next() {
		var cid, notNull, primary int
		var name, kind string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primary); err != nil {
			return nil, nil, err
		}
		cols = append(cols, mirrorColumn{name: name, pkey: primary})
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	columns := make([]string, 0, len(cols))
	keys := make([]string, 0, len(cols))
	for _, col := range cols {
		columns = append(columns, col.name)
	}
	for order := 1; ; order++ {
		found := false
		for _, col := range cols {
			if col.pkey == order {
				keys = append(keys, col.name)
				found = true
			}
		}
		if !found {
			break
		}
	}
	if len(keys) == 0 {
		return nil, nil, fmt.Errorf("table has no primary key")
	}
	return columns, keys, nil
}

func mirrorQueryDriver(db mirrorQueryer) string {
	switch adapter := db.(type) {
	case mirrorQueryAdapter:
		return adapter.driver
	case sqlDBQueryAdapter:
		return adapter.driver
	default:
		return "sqlite"
	}
}

func listDatabaseTables(ctx context.Context, db mirrorQueryer, driver string) ([]string, error) {
	query := `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`
	if isRemoteDriver(driver) && normalizeDriver(driver) != "libsql" {
		query = `SELECT table_name FROM information_schema.tables WHERE table_type = 'BASE TABLE'`
		if normalizeDriver(driver) == "pgx" {
			query += ` AND table_schema = current_schema()`
		} else if normalizeDriver(driver) == "sqlserver" {
			query += ` AND table_schema = 'dbo'`
		} else if normalizeDriver(driver) == "mysql" {
			query += ` AND table_schema = DATABASE()`
		}
		query += ` ORDER BY table_name`
	}
	rows, err := db.QueryContext(ctx, rewriteDatabaseIdentifiers(query, driver))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			return nil, err
		}
		tables = append(tables, table)
	}
	return tables, rows.Err()
}

func readRowByKey(ctx context.Context, db mirrorQueryer, table string, keyColumns []string, key map[string]any, columns []string) (map[string]any, error) {
	driver := mirrorQueryDriver(db)
	where, args := keyPredicate(keyColumns, key, driver)
	quoted := make([]string, len(columns))
	for i, column := range columns {
		quoted[i] = quoteIdentifierForDriver(column, driver)
	}
	values := make([]any, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	err := db.QueryRowContext(ctx, `SELECT `+strings.Join(quoted, ",")+` FROM `+quoteIdentifierForDriver(table, driver)+` WHERE `+where, args...).Scan(dest...)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	row := make(map[string]any, len(columns))
	for i, column := range columns {
		row[column] = normalizeJournalValue(values[i])
	}
	return row, nil
}

func upsertRow(ctx context.Context, tx mirrorExecer, table string, columns, primaryKey []string, row map[string]any) error {
	driver := "sqlite"
	if provider, ok := tx.(interface{ databaseDriver() string }); ok {
		driver = normalizeDriver(provider.databaseDriver())
	}
	quote := func(value string) string { return quoteIdentifierForDriver(value, driver) }
	quoted := make([]string, len(columns))
	values := make([]any, len(columns))
	for i, column := range columns {
		quoted[i] = quote(column)
		value := row[column]
		if tagged, ok := value.(map[string]any); ok {
			if encoded, ok := tagged["$blob"].(string); ok {
				decoded, err := hex.DecodeString(encoded)
				if err != nil {
					return fmt.Errorf("decode blob column %q: %w", column, err)
				}
				value = decoded
			}
		}
		values[i] = value
	}
	valuesSQL := strings.TrimRight(strings.Repeat("?,", len(columns)), ",")
	statement := `INSERT OR REPLACE INTO ` + quote(table) + ` (` + strings.Join(quoted, ",") + `) VALUES (` + valuesSQL + ")"
	if isRemoteDriver(driver) {
		switch driver {
		case "pgx":
			keys := quotedColumnListForDriver(primaryKey, driver)
			updates := make([]string, 0, len(columns)-len(primaryKey))
			keySet := make(map[string]bool, len(primaryKey))
			for _, key := range primaryKey {
				keySet[key] = true
			}
			for _, column := range columns {
				if !keySet[column] {
					updates = append(updates, quote(column)+` = EXCLUDED.`+quote(column))
				}
			}
			statement = `INSERT INTO ` + quote(table) + ` (` + strings.Join(quoted, ",") + `) VALUES (` + valuesSQL + `) ON CONFLICT (` + keys + `) `
			if len(updates) == 0 {
				statement += `DO NOTHING`
			} else {
				statement += `DO UPDATE SET ` + strings.Join(updates, ",")
			}
		case "mysql":
			updates := make([]string, 0, len(columns))
			for _, column := range columns {
				updates = append(updates, quote(column)+` = VALUES(`+quote(column)+`)`)
			}
			statement = `INSERT INTO ` + quote(table) + ` (` + strings.Join(quoted, ",") + `) VALUES (` + valuesSQL + `) ON DUPLICATE KEY UPDATE ` + strings.Join(updates, ",")
		case "sqlserver":
			selects, match, updates, sourceValues := make([]string, len(columns)), make([]string, 0, len(primaryKey)), make([]string, 0, len(columns)-len(primaryKey)), make([]string, len(columns))
			keySet := make(map[string]bool, len(primaryKey))
			for _, key := range primaryKey {
				keySet[key] = true
			}
			for i, column := range columns {
				selects[i] = `? AS ` + quote(column)
				sourceValues[i] = `source.` + quote(column)
				if keySet[column] {
					match = append(match, `target.`+quote(column)+` = source.`+quote(column))
				} else {
					updates = append(updates, `target.`+quote(column)+` = source.`+quote(column))
				}
			}
			statement = `MERGE ` + quote(table) + ` AS target USING (SELECT ` + strings.Join(selects, ",") + `) AS source ON ` + strings.Join(match, ` AND `)
			if len(updates) > 0 {
				statement += ` WHEN MATCHED THEN UPDATE SET ` + strings.Join(updates, ",")
			}
			statement += ` WHEN NOT MATCHED THEN INSERT (` + strings.Join(quoted, ",") + `) VALUES (` + strings.Join(sourceValues, ",") + `);`
			merged := make([]any, len(values))
			copy(merged, values)
			values = merged
		}
	}
	_, err := tx.ExecContext(ctx, statement, values...)
	return err
}

func deleteByKey(ctx context.Context, tx mirrorExecer, table string, keyColumns []string, key map[string]any) error {
	driver := "sqlite"
	if provider, ok := tx.(interface{ databaseDriver() string }); ok {
		driver = provider.databaseDriver()
	}
	where, args := keyPredicate(keyColumns, key, driver)
	_, err := tx.ExecContext(ctx, `DELETE FROM `+quoteIdentifierForDriver(table, driver)+` WHERE `+where, args...)
	return err
}

func keyPredicate(columns []string, key map[string]any, driver string) (string, []any) {
	parts := make([]string, len(columns))
	args := make([]any, len(columns))
	for i, column := range columns {
		parts[i] = quoteIdentifierForDriver(column, driver) + ` = ?`
		args[i] = key[column]
	}
	return strings.Join(parts, " AND "), args
}

func jsonRowsEqual(row map[string]any, encoded []byte) bool {
	var base map[string]any
	if json.Unmarshal(encoded, &base) != nil {
		return false
	}
	left, _ := json.Marshal(row)
	right, _ := json.Marshal(base)
	return string(left) == string(right)
}

func normalizeSQLValue(value any) any {
	if bytes, ok := value.([]byte); ok {
		return string(bytes)
	}
	return value
}

func normalizeJournalValue(value any) any {
	if data, ok := value.([]byte); ok {
		return map[string]any{"$blob": hex.EncodeToString(data)}
	}
	return value
}

func hasColumn(columns []string, name string) bool {
	for _, column := range columns {
		if column == name {
			return true
		}
	}
	return false
}

func remoteTableNameForDriver(table, driver string) string {
	return databaseObjectName(strings.TrimPrefix(table, "srv_"), driver)
}

func valueOrEmpty(row map[string]any, key string) string {
	if row == nil {
		return "<absent>"
	}
	return fmt.Sprint(row[key])
}

func isRemoteConnectionError(err error) bool {
	if err == nil {
		return false
	}
	var networkError net.Error
	if errors.As(err, &networkError) || errors.Is(err, sql.ErrConnDone) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ETIMEDOUT) {
		return true
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{"connection refused", "connection reset", "connection closed", "failed to connect", "dial tcp", "no such host", "network is unreachable", "host is unreachable", "i/o timeout", "timed out", "unexpected eof", "server is unavailable", "service unavailable", "bad gateway", "gateway timeout", "transport is closing", "broken pipe", "database is closed", "status code 502", "status code 503", "status code 504"} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func (c *CachedDB) encryptMirrorSecret(value any) (string, error) {
	plain := fmt.Sprint(normalizeSQLValue(value))
	sealed, err := secretbox.Seal(c.config.EncryptionKey, []byte(plain))
	if err != nil {
		return "", err
	}
	return "enc:v1:" + base64.StdEncoding.EncodeToString(sealed), nil
}

func (c *CachedDB) decryptMirrorSecret(value any) (string, error) {
	encoded := fmt.Sprint(normalizeSQLValue(value))
	if !strings.HasPrefix(encoded, "enc:v1:") {
		return encoded, nil
	}
	ciphertext, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, "enc:v1:"))
	if err != nil {
		return "", fmt.Errorf("decode encrypted mirror secret: %w", err)
	}
	plain, err := secretbox.Open(c.config.EncryptionKey, ciphertext)
	if err != nil {
		return "", fmt.Errorf("open encrypted mirror secret: %w", err)
	}
	return string(plain), nil
}

func (c *CachedDB) localAppSecret(key string) ([]byte, error) {
	ctx, cancel := dbCtx(dbReadTimeout)
	var stored string
	err := c.cache.db.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE key=?`, key).Scan(&stored)
	cancel()
	if err == nil {
		plain, err := c.decryptMirrorSecret(stored)
		if err != nil {
			return nil, fmt.Errorf("app_secrets: decrypt %q: %w", key, err)
		}
		decoded, err := base64.StdEncoding.DecodeString(plain)
		if err != nil {
			return nil, fmt.Errorf("app_secrets: decode %q: %w", key, err)
		}
		return decoded, nil
	}
	if err != sql.ErrNoRows {
		return nil, fmt.Errorf("app_secrets: query %q: %w", key, err)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("app_secrets: generate %q: %w", key, err)
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	sealed, err := c.encryptMirrorSecret(encoded)
	if err != nil {
		return nil, fmt.Errorf("app_secrets: encrypt %q: %w", key, err)
	}
	ctx, cancel = dbCtx(dbWriteTimeout)
	err = c.cache.Write(ctx, func(tx WriteTx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO app_secrets(key,value,created_at,updated_at) VALUES(?,?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, key, sealed)
		return err
	})
	cancel()
	if err == nil {
		return raw, nil
	}
	ctx, cancel = dbCtx(dbReadTimeout)
	defer cancel()
	if readErr := c.cache.db.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE key=?`, key).Scan(&stored); readErr != nil {
		return nil, fmt.Errorf("app_secrets: insert %q: %w", key, err)
	}
	plain, openErr := c.decryptMirrorSecret(stored)
	if openErr != nil {
		return nil, openErr
	}
	return base64.StdEncoding.DecodeString(plain)
}

func (c *CachedDB) cachedAppSecret(key string) ([]byte, bool) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var stored string
	if err := c.cache.db.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE key=?`, key).Scan(&stored); err != nil {
		return nil, false
	}
	plain, err := c.decryptMirrorSecret(stored)
	if err != nil {
		return nil, false
	}
	secret, err := base64.StdEncoding.DecodeString(plain)
	return secret, err == nil
}

func (c *CachedDB) EnsureAppSecret(key string) ([]byte, error) {
	if c.IsDegraded() {
		return c.localAppSecret(key)
	}
	if c.cacheTableFresh("app_secrets") {
		if secret, ok := c.cachedAppSecret(key); ok {
			return secret, nil
		}
	}
	secret, err := c.remote.EnsureAppSecret(key)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.localAppSecret(key)
	}
	if err == nil {
		encoded := base64.StdEncoding.EncodeToString(secret)
		sealed, sealErr := c.encryptMirrorSecret(encoded)
		if sealErr != nil || c.setLocalAppSecret(key, sealed) != nil {
			c.invalidateMirrorSecret(key)
		}
	}
	return secret, err
}

func (c *CachedDB) SetAppSecretValue(key, value string) error {
	if c.IsDegraded() {
		sealed, err := c.encryptMirrorSecret(value)
		if err != nil {
			return err
		}
		return c.setLocalAppSecret(key, sealed)
	}
	if err := c.remote.SetAppSecretValue(key, value); err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			sealed, sealErr := c.encryptMirrorSecret(value)
			if sealErr != nil {
				return sealErr
			}
			return c.setLocalAppSecret(key, sealed)
		}
		return err
	}
	sealed, err := c.encryptMirrorSecret(value)
	if err != nil || c.setLocalAppSecret(key, sealed) != nil {
		log.Printf("WARN: database cache could not apply a successful remote app secret write")
		c.invalidateMirrorSecret(key)
	}
	return nil
}

func (c *CachedDB) setLocalAppSecret(key, value string) error {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	return c.cache.Write(ctx, func(tx WriteTx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO app_secrets(key,value,created_at,updated_at) VALUES(?,?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=CURRENT_TIMESTAMP`, key, value)
		return err
	})
}

func (c *CachedDB) invalidateMirrorSecret(key string) {
	ctx, cancel := dbCtx(dbWriteTimeout)
	defer cancel()
	if _, err := c.cache.db.ExecContext(ctx, `DELETE FROM app_secrets WHERE key=?`, key); err != nil {
		c.dirty.Store(true)
	}
}

func (c *CachedDB) DeleteAppSecretValue(key string) error {
	if c.IsDegraded() {
		return c.cache.DeleteAppSecretValue(key)
	}
	err := c.remote.DeleteAppSecretValue(key)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.DeleteAppSecretValue(key)
	}
	if err == nil {
		ctx, cancel := dbCtx(dbWriteTimeout)
		_, mirrorErr := c.cache.db.ExecContext(ctx, `DELETE FROM app_secrets WHERE key=?`, key)
		cancel()
		if mirrorErr != nil {
			c.dirty.Store(true)
		}
	}
	return err
}

func (c *CachedDB) RotateAppSecret(key string, raw []byte) error {
	if c.IsDegraded() {
		return fmt.Errorf("secret rotation is unavailable while the remote database is unreachable")
	}
	if err := c.remote.RotateAppSecret(key, raw); err != nil {
		if isRemoteConnectionError(err) {
			_ = c.SetDegraded(true)
			return fmt.Errorf("secret rotation is unavailable while the remote database is unreachable")
		}
		return err
	}
	ctx, cancel := dbCtx(dbReadTimeout)
	var previous string
	err := c.remote.db.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE key=?`, key+PreviousSecretSuffix).Scan(&previous)
	cancel()
	if err != nil {
		return err
	}
	sealedPrevious, err := c.encryptMirrorSecret(previous)
	if err != nil {
		return err
	}
	sealedCurrent, err := c.encryptMirrorSecret(base64.StdEncoding.EncodeToString(raw))
	if err != nil {
		return err
	}
	if err := c.setLocalAppSecret(key+PreviousSecretSuffix, sealedPrevious); err != nil {
		c.invalidateMirrorSecret(key + PreviousSecretSuffix)
	}
	if err := c.setLocalAppSecret(key, sealedCurrent); err != nil {
		c.invalidateMirrorSecret(key)
	}
	return nil
}

// RotateCookieSigningKeyIfDue keeps the mirror synchronized only after the
// remote primary commits the rotation. A degraded mirror never creates a
// divergent key version.
func (c *CachedDB) RotateCookieSigningKeyIfDue(now time.Time, age, grace time.Duration) (bool, error) {
	if c.IsDegraded() {
		return false, fmt.Errorf("cookie key rotation is unavailable while the remote database is unreachable")
	}
	rotated, err := c.remote.RotateCookieSigningKeyIfDue(now, age, grace)
	if err != nil {
		if isRemoteConnectionError(err) {
			_ = c.SetDegraded(true)
			return false, fmt.Errorf("cookie key rotation is unavailable while the remote database is unreachable")
		}
		return false, err
	}
	if !rotated {
		return false, nil
	}
	current, err := c.remote.EnsureAppSecret("cookie_signing_key")
	if err != nil {
		return true, err
	}
	previous, found, err := c.remote.PreviousAppSecret("cookie_signing_key", now)
	if err != nil || !found {
		return true, fmt.Errorf("cookie key rotation committed but mirror refresh failed")
	}
	for key, value := range map[string]string{
		"cookie_signing_key":          base64.StdEncoding.EncodeToString(current),
		"cookie_signing_key_previous": base64.StdEncoding.EncodeToString(previous),
		"cookie_signing_key_previous_until": now.Add(grace).UTC().Format(time.RFC3339Nano),
	} {
		sealed, err := c.encryptMirrorSecret(value)
		if err != nil {
			return true, err
		}
		if err := c.setLocalAppSecret(key, sealed); err != nil {
			c.invalidateMirrorSecret(key)
			return true, fmt.Errorf("cookie key rotation committed but mirror refresh failed")
		}
	}
	return true, nil
}

// PreviousAppSecret reads an unexpired prior key from the remote primary or
// from its encrypted local mirror during a remote outage.
func (c *CachedDB) PreviousAppSecret(key string, now time.Time) ([]byte, bool, error) {
	if !c.IsDegraded() {
		value, exists, err := c.remote.PreviousAppSecret(key, now)
		if err == nil {
			return value, exists, nil
		}
		if !isRemoteConnectionError(err) || c.SetDegraded(true) != nil {
			return nil, false, err
		}
	}
	previous, err := c.localSecretText(key + PreviousSecretSuffix)
	if err != nil {
		return nil, false, err
	}
	untilText, err := c.localSecretText(key + PreviousSecretSuffix + "_until")
	if err != nil {
		return nil, false, err
	}
	if previous == "" || untilText == "" {
		return nil, false, nil
	}
	until, err := time.Parse(time.RFC3339Nano, untilText)
	if err != nil || !now.Before(until) {
		return nil, false, nil
	}
	value, err := base64.StdEncoding.DecodeString(previous)
	if err != nil {
		return nil, false, err
	}
	return value, true, nil
}

func (c *CachedDB) localSecretText(key string) (string, error) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var stored string
	err := c.cache.db.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE key=?`, key).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return c.decryptMirrorSecret(stored)
}

// DeleteExpiredPreviousAppSecrets removes retired key versions from the
// remote primary and then reconciles the local mirror.
func (c *CachedDB) DeleteExpiredPreviousAppSecrets(now time.Time) (int64, error) {
	if c.IsDegraded() {
		return 0, fmt.Errorf("secret retirement is unavailable while the remote database is unreachable")
	}
	deleted, err := c.remote.DeleteExpiredPreviousAppSecrets(now)
	if err != nil {
		return 0, err
	}
	c.reconcileAfterRemoteWrite()
	return deleted, nil
}

func (c *CachedDB) ParkAppSecret(key string, raw []byte) error {
	if c.IsDegraded() {
		return fmt.Errorf("secret rotation is unavailable while the remote database is unreachable")
	}
	if err := c.remote.ParkAppSecret(key, raw); err != nil {
		if isRemoteConnectionError(err) {
			_ = c.SetDegraded(true)
			return fmt.Errorf("secret rotation is unavailable while the remote database is unreachable")
		}
		return err
	}
	sealed, err := c.encryptMirrorSecret(base64.StdEncoding.EncodeToString(raw))
	if err != nil {
		return err
	}
	if err := c.setLocalAppSecret(key, sealed); err != nil {
		c.invalidateMirrorSecret(key)
	}
	return nil
}

func (c *CachedDB) FreshAppSecret(key string, maxAge time.Duration) ([]byte, bool) {
	if c.IsDegraded() {
		return c.freshLocalAppSecret(key, maxAge)
	}
	if c.cacheTableFresh("app_secrets") {
		if value, ok := c.freshLocalAppSecret(key, maxAge); ok {
			return value, true
		}
	}
	value, ok := c.remote.FreshAppSecret(key, maxAge)
	if !ok {
		ctx, cancel := dbCtx(dbReadTimeout)
		err := c.remote.CheckConnection(ctx)
		cancel()
		if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return c.freshLocalAppSecret(key, maxAge)
		}
	}
	return value, ok
}

func (c *CachedDB) freshLocalAppSecret(key string, maxAge time.Duration) ([]byte, bool) {
	ctx, cancel := dbCtx(dbReadTimeout)
	defer cancel()
	var value string
	var updated time.Time
	if err := c.cache.db.QueryRowContext(ctx, `SELECT value,updated_at FROM app_secrets WHERE key=?`, key).Scan(&value, &updated); err != nil || time.Since(updated) > maxAge {
		return nil, false
	}
	plain, err := c.decryptMirrorSecret(value)
	if err != nil {
		return nil, false
	}
	raw, err := base64.StdEncoding.DecodeString(plain)
	return raw, err == nil
}

func (c *CachedDB) remoteWrite(remote, local func() error) error {
	if c.IsDegraded() {
		return local()
	}
	if err := remote(); err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return local()
		}
		return err
	}
	c.reconcileAfterRemoteWrite()
	return nil
}

func (c *CachedDB) Write(ctx context.Context, fn func(WriteTx) error) error {
	if c.IsDegraded() {
		return c.cache.Write(ctx, fn)
	}
	if err := c.remote.Write(ctx, fn); err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return c.cache.Write(ctx, fn)
		}
		return err
	}
	c.reconcileAfterRemoteWrite()
	return nil
}

func (c *CachedDB) WriteWithTimeout(ctx context.Context, timeout time.Duration, fn func(WriteTx) error) error {
	if c.IsDegraded() {
		return c.cache.WriteWithTimeout(ctx, timeout, fn)
	}
	if err := c.remote.WriteWithTimeout(ctx, timeout, fn); err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return c.cache.WriteWithTimeout(ctx, timeout, fn)
		}
		return err
	}
	c.reconcileAfterRemoteWrite()
	return nil
}

func (c *CachedDB) reconcileAfterRemoteWrite() {
	if err := c.syncOnce(); err != nil {
		c.dirty.Store(true)
		log.Printf("WARN: database mirror could not reconcile a successful remote write")
	}
}

func (c *CachedDB) UpsertSchedulerTask(task *TaskState) error {
	return c.remoteWrite(func() error { return c.remote.UpsertSchedulerTask(task) }, func() error { return c.cache.UpsertSchedulerTask(task) })
}

func (c *CachedDB) UpdateTaskRun(taskID, lockOwner string, lastRun time.Time, status, lastError string, runCount, failCount int64, nextRun time.Time) error {
	return c.remoteWrite(func() error {
		return c.remote.UpdateTaskRun(taskID, lockOwner, lastRun, status, lastError, runCount, failCount, nextRun)
	}, func() error {
		return c.cache.UpdateTaskRun(taskID, lockOwner, lastRun, status, lastError, runCount, failCount, nextRun)
	})
}

func (c *CachedDB) SetTaskEnabled(taskID string, enabled bool) error {
	return c.remoteWrite(func() error { return c.remote.SetTaskEnabled(taskID, enabled) }, func() error { return c.cache.SetTaskEnabled(taskID, enabled) })
}

func (c *CachedDB) RecordTaskHistory(history *TaskHistory) error {
	return c.remoteWrite(func() error { return c.remote.RecordTaskHistory(history) }, func() error { return c.cache.RecordTaskHistory(history) })
}

func (c *CachedDB) TryAcquireSchedulerTaskLock(taskID, lockOwner string, now time.Time, lease time.Duration) (bool, error) {
	if c.IsDegraded() {
		return c.cache.TryAcquireSchedulerTaskLock(taskID, lockOwner, now, lease)
	}
	acquired, err := c.remote.TryAcquireSchedulerTaskLock(taskID, lockOwner, now, lease)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.TryAcquireSchedulerTaskLock(taskID, lockOwner, now, lease)
	}
	if err == nil && acquired {
		c.reconcileAfterRemoteWrite()
	}
	return acquired, err
}

func (c *CachedDB) CreateAPIToken(hash, prefix, resourceType, resourceID string, expiresAt *time.Time) error {
	return c.remoteWrite(func() error { return c.remote.CreateAPIToken(hash, prefix, resourceType, resourceID, expiresAt) }, func() error { return c.cache.CreateAPIToken(hash, prefix, resourceType, resourceID, expiresAt) })
}

func (c *CachedDB) VerifyAPIToken(hash [32]byte, resourceType, resourceID string) error {
	return c.remoteWrite(func() error { return c.remote.VerifyAPIToken(hash, resourceType, resourceID) }, func() error { return c.cache.VerifyAPIToken(hash, resourceType, resourceID) })
}

func (c *CachedDB) RevokeAPIToken(prefix, reason string) error {
	return c.remoteWrite(func() error { return c.remote.RevokeAPIToken(prefix, reason) }, func() error { return c.cache.RevokeAPIToken(prefix, reason) })
}

func (c *CachedDB) DeleteExpiredAPITokens() (int64, error) {
	if c.IsDegraded() {
		return c.cache.DeleteExpiredAPITokens()
	}
	count, err := c.remote.DeleteExpiredAPITokens()
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.DeleteExpiredAPITokens()
	}
	if err == nil && count > 0 {
		c.reconcileAfterRemoteWrite()
	}
	return count, err
}

func (c *CachedDB) CreateSecurityReport(report *SecurityReport) error {
	return c.remoteWrite(func() error { return c.remote.CreateSecurityReport(report) }, func() error { return c.cache.CreateSecurityReport(report) })
}

func (c *CachedDB) UpdateSecurityReportStatus(id, status, comment string) error {
	return c.remoteWrite(func() error { return c.remote.UpdateSecurityReportStatus(id, status, comment) }, func() error { return c.cache.UpdateSecurityReportStatus(id, status, comment) })
}

func (c *CachedDB) MarkSecurityReportTokenUsed(id string, at time.Time) (bool, error) {
	if c.IsDegraded() {
		return c.cache.MarkSecurityReportTokenUsed(id, at)
	}
	claimed, err := c.remote.MarkSecurityReportTokenUsed(id, at)
	if err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return c.cache.MarkSecurityReportTokenUsed(id, at)
		}
		return false, err
	}
	if !claimed {
		return false, nil
	}
	if _, err := c.cache.MarkSecurityReportTokenUsed(id, at); err != nil {
		return false, err
	}
	c.reconcileAfterRemoteWrite()
	return true, nil
}

func (c *CachedDB) UpsertSecurityKeypair(keypair *SecurityKeypair) error {
	return c.remoteWrite(func() error { return c.remote.UpsertSecurityKeypair(keypair) }, func() error { return c.cache.UpsertSecurityKeypair(keypair) })
}

func (c *CachedDB) PutServerStateIfAbsent(key, value string) error {
	return c.remoteWrite(func() error { return c.remote.PutServerStateIfAbsent(key, value) }, func() error { return c.cache.PutServerStateIfAbsent(key, value) })
}

func (c *CachedDB) SetServerState(key, value string) error {
	return c.remoteWrite(func() error { return c.remote.SetServerState(key, value) }, func() error { return c.cache.SetServerState(key, value) })
}

func (c *CachedDB) InsertAuditMirror(timestamp int64, level, category, action, actorIP, targetType, targetID, details string, success bool) error {
	return c.remoteWrite(func() error {
		return c.remote.InsertAuditMirror(timestamp, level, category, action, actorIP, targetType, targetID, details, success)
	}, func() error {
		return c.cache.InsertAuditMirror(timestamp, level, category, action, actorIP, targetType, targetID, details, success)
	})
}

// DeleteAuditMirrorBefore keeps remote and cached audit mirrors on the same
// configured retention horizon.
func (c *CachedDB) DeleteAuditMirrorBefore(cutoff time.Time) (int64, error) {
	if c.IsDegraded() {
		return c.cache.DeleteAuditMirrorBefore(cutoff)
	}
	deleted, err := c.remote.DeleteAuditMirrorBefore(cutoff)
	if err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return c.cache.DeleteAuditMirrorBefore(cutoff)
		}
		return 0, err
	}
	c.reconcileAfterRemoteWrite()
	return deleted, nil
}

func (c *CachedDB) DeleteExpiredSecurityReports(cutoff time.Time) (int64, error) {
	if c.IsDegraded() {
		return c.cache.DeleteExpiredSecurityReports(cutoff)
	}
	count, err := c.remote.DeleteExpiredSecurityReports(cutoff)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.DeleteExpiredSecurityReports(cutoff)
	}
	if err == nil && count > 0 {
		c.reconcileAfterRemoteWrite()
	}
	return count, err
}

func (c *CachedDB) GetSchedulerTask(id string) (*TaskState, error) {
	if c.IsDegraded() {
		return c.cache.GetSchedulerTask(id)
	}
	if c.cacheTableFresh("scheduler_tasks") {
		if value, err := c.cache.GetSchedulerTask(id); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.GetSchedulerTask(id)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.GetSchedulerTask(id)
	}
	return value, err
}

func (c *CachedDB) ListSchedulerTasks() ([]*TaskState, error) {
	if c.IsDegraded() {
		return c.cache.ListSchedulerTasks()
	}
	if c.cacheTableFresh("scheduler_tasks") {
		if value, err := c.cache.ListSchedulerTasks(); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.ListSchedulerTasks()
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.ListSchedulerTasks()
	}
	return value, err
}

func (c *CachedDB) ListTaskHistory(taskID string, limit int) ([]*TaskHistory, error) {
	if c.IsDegraded() {
		return c.cache.ListTaskHistory(taskID, limit)
	}
	if c.cacheTableFresh("scheduler_history") {
		if value, err := c.cache.ListTaskHistory(taskID, limit); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.ListTaskHistory(taskID, limit)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.ListTaskHistory(taskID, limit)
	}
	return value, err
}

func (c *CachedDB) ValidateAPIToken(hash [32]byte, resourceType string) error {
	if c.IsDegraded() {
		return c.cache.ValidateAPIToken(hash, resourceType)
	}
	if c.cacheTableFresh("api_tokens") {
		if err := c.cache.ValidateAPIToken(hash, resourceType); err == nil {
			return nil
		}
	}
	err := c.remote.ValidateAPIToken(hash, resourceType)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.ValidateAPIToken(hash, resourceType)
	}
	return err
}

func (c *CachedDB) ListAPITokens() ([]*APITokenRecord, error) {
	if c.IsDegraded() {
		return c.cache.ListAPITokens()
	}
	if c.cacheTableFresh("api_tokens") {
		if value, err := c.cache.ListAPITokens(); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.ListAPITokens()
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.ListAPITokens()
	}
	return value, err
}

func (c *CachedDB) GetAPITokenByPrefix(prefix string) (*APITokenRecord, error) {
	if c.IsDegraded() {
		return c.cache.GetAPITokenByPrefix(prefix)
	}
	if c.cacheTableFresh("api_tokens") {
		if value, err := c.cache.GetAPITokenByPrefix(prefix); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.GetAPITokenByPrefix(prefix)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.GetAPITokenByPrefix(prefix)
	}
	return value, err
}

func (c *CachedDB) HasAPITokenPrefix(prefix string) (bool, error) {
	if c.IsDegraded() {
		return c.cache.HasAPITokenPrefix(prefix)
	}
	if c.cacheTableFresh("api_tokens") {
		if value, err := c.cache.HasAPITokenPrefix(prefix); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.HasAPITokenPrefix(prefix)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.HasAPITokenPrefix(prefix)
	}
	return value, err
}

func (c *CachedDB) FindResourceIDByToken(hash [32]byte, resourceType string) (string, error) {
	if c.IsDegraded() {
		return c.cache.FindResourceIDByToken(hash, resourceType)
	}
	if c.cacheTableFresh("api_tokens") {
		if value, err := c.cache.FindResourceIDByToken(hash, resourceType); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.FindResourceIDByToken(hash, resourceType)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.FindResourceIDByToken(hash, resourceType)
	}
	return value, err
}

func (c *CachedDB) GetSecurityReport(id string) (*SecurityReport, error) {
	if c.IsDegraded() {
		return c.cache.GetSecurityReport(id)
	}
	if c.cacheTableFresh("security_reports") {
		if value, err := c.cache.GetSecurityReport(id); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.GetSecurityReport(id)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.GetSecurityReport(id)
	}
	return value, err
}

func (c *CachedDB) ListSecurityReports(status string) ([]*SecurityReport, error) {
	if c.IsDegraded() {
		return c.cache.ListSecurityReports(status)
	}
	if c.cacheTableFresh("security_reports") {
		if value, err := c.cache.ListSecurityReports(status); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.ListSecurityReports(status)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.ListSecurityReports(status)
	}
	return value, err
}

func (c *CachedDB) UpdateSecurityReportMetadata(id string, update SecurityReportUpdate) (string, error) {
	var oldStatus string
	err := c.remoteWrite(func() error {
		var err error
		oldStatus, err = c.remote.UpdateSecurityReportMetadata(id, update)
		return err
	}, func() error {
		var err error
		oldStatus, err = c.cache.UpdateSecurityReportMetadata(id, update)
		return err
	})
	return oldStatus, err
}

func (c *CachedDB) ListDisclosedSecurityReports() ([]*SecurityReport, error) {
	if c.IsDegraded() {
		return c.cache.ListDisclosedSecurityReports()
	}
	if c.cacheTableFresh("security_reports") {
		if value, err := c.cache.ListDisclosedSecurityReports(); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.ListDisclosedSecurityReports()
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.ListDisclosedSecurityReports()
	}
	return value, err
}

func (c *CachedDB) GetSecurityKeypair() (*SecurityKeypair, error) {
	if c.IsDegraded() {
		return c.cache.GetSecurityKeypair()
	}
	if c.cacheTableFresh("security_pgp_key_metadata") {
		if value, err := c.cache.GetSecurityKeypair(); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.GetSecurityKeypair()
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.GetSecurityKeypair()
	}
	return value, err
}

func (c *CachedDB) GetOwnerDefaultVisibility(id string) (int, error) {
	if c.IsDegraded() {
		return c.cache.GetOwnerDefaultVisibility(id)
	}
	if c.cacheTableFresh("owners") {
		if value, err := c.cache.GetOwnerDefaultVisibility(id); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.GetOwnerDefaultVisibility(id)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.GetOwnerDefaultVisibility(id)
	}
	return value, err
}

func (c *CachedDB) SetOwnerDefaultVisibility(id string, visibility int) error {
	return c.remoteWrite(func() error { return c.remote.SetOwnerDefaultVisibility(id, visibility) }, func() error { return c.cache.SetOwnerDefaultVisibility(id, visibility) })
}

func (c *CachedDB) CreateOwnerWithPrimaryToken(id, hash, prefix, suffix, encrypted string) error {
	return c.remoteWrite(func() error { return c.remote.CreateOwnerWithPrimaryToken(id, hash, prefix, suffix, encrypted) }, func() error { return c.cache.CreateOwnerWithPrimaryToken(id, hash, prefix, suffix, encrypted) })
}

func (c *CachedDB) GetOwnerTokenByHash(hash [32]byte) (*APITokenRecord, error) {
	if c.IsDegraded() {
		return c.cache.GetOwnerTokenByHash(hash)
	}
	value, err := c.remote.GetOwnerTokenByHash(hash)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.GetOwnerTokenByHash(hash)
	}
	if err == nil {
		c.reconcileAfterRemoteWrite()
	}
	return value, err
}

func (c *CachedDB) GetOwnerTokenByID(owner string, id int64) (*APITokenRecord, error) {
	if c.IsDegraded() {
		return c.cache.GetOwnerTokenByID(owner, id)
	}
	if c.cacheTableFresh("api_tokens") {
		if value, err := c.cache.GetOwnerTokenByID(owner, id); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.GetOwnerTokenByID(owner, id)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.GetOwnerTokenByID(owner, id)
	}
	return value, err
}

func (c *CachedDB) GetOwnerTokenByPublicID(owner, id string) (*APITokenRecord, error) {
	if c.IsDegraded() {
		return c.cache.GetOwnerTokenByPublicID(owner, id)
	}
	if c.cacheTableFresh("api_tokens") {
		if value, err := c.cache.GetOwnerTokenByPublicID(owner, id); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.GetOwnerTokenByPublicID(owner, id)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.GetOwnerTokenByPublicID(owner, id)
	}
	return value, err
}

func (c *CachedDB) CreateLinkedToken(owner, hash, prefix, suffix, name, encrypted string, expires *time.Time, maxActive int) (int64, error) {
	if c.IsDegraded() {
		return c.cache.CreateLinkedToken(owner, hash, prefix, suffix, name, encrypted, expires, maxActive)
	}
	id, err := c.remote.CreateLinkedToken(owner, hash, prefix, suffix, name, encrypted, expires, maxActive)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.CreateLinkedToken(owner, hash, prefix, suffix, name, encrypted, expires, maxActive)
	}
	if err == nil {
		c.reconcileAfterRemoteWrite()
	}
	return id, err
}

func (c *CachedDB) CreateLinkedTokenWithScope(owner, hash, prefix, suffix, name, encrypted, scope string, expires *time.Time, maxActive int) (int64, error) {
	if c.IsDegraded() {
		return c.cache.CreateLinkedTokenWithScope(owner, hash, prefix, suffix, name, encrypted, scope, expires, maxActive)
	}
	id, err := c.remote.CreateLinkedTokenWithScope(owner, hash, prefix, suffix, name, encrypted, scope, expires, maxActive)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.CreateLinkedTokenWithScope(owner, hash, prefix, suffix, name, encrypted, scope, expires, maxActive)
	}
	if err == nil {
		c.reconcileAfterRemoteWrite()
	}
	return id, err
}

func (c *CachedDB) ListOwnerTokens(owner string) ([]*APITokenRecord, error) {
	if c.IsDegraded() {
		return c.cache.ListOwnerTokens(owner)
	}
	if c.cacheTableFresh("api_tokens") {
		if value, err := c.cache.ListOwnerTokens(owner); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.ListOwnerTokens(owner)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.ListOwnerTokens(owner)
	}
	return value, err
}

func (c *CachedDB) RotateOwnerToken(owner string, id int64, hash, prefix, suffix, encrypted string) error {
	return c.remoteWrite(func() error { return c.remote.RotateOwnerToken(owner, id, hash, prefix, suffix, encrypted) }, func() error { return c.cache.RotateOwnerToken(owner, id, hash, prefix, suffix, encrypted) })
}

func (c *CachedDB) UpdateOwnerToken(owner string, id int64, name string, expires *time.Time, maxActive int) error {
	return c.remoteWrite(func() error { return c.remote.UpdateOwnerToken(owner, id, name, expires, maxActive) }, func() error { return c.cache.UpdateOwnerToken(owner, id, name, expires, maxActive) })
}

func (c *CachedDB) RevokeOwnerToken(owner string, id int64) error {
	return c.remoteWrite(func() error { return c.remote.RevokeOwnerToken(owner, id) }, func() error { return c.cache.RevokeOwnerToken(owner, id) })
}

func (c *CachedDB) DeleteOwner(owner string) (int64, int64, error) {
	if c.IsDegraded() {
		return c.cache.DeleteOwner(owner)
	}
	tokens, resources, err := c.remote.DeleteOwner(owner)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.DeleteOwner(owner)
	}
	if err == nil {
		c.reconcileAfterRemoteWrite()
	}
	return tokens, resources, err
}

func (c *CachedDB) PurgeIdleOwners(days int) (int64, error) {
	if c.IsDegraded() {
		return c.cache.PurgeIdleOwners(days)
	}
	count, err := c.remote.PurgeIdleOwners(days)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.PurgeIdleOwners(days)
	}
	if err == nil && count > 0 {
		c.reconcileAfterRemoteWrite()
	}
	return count, err
}

func (c *CachedDB) ListAllAPITokens() ([]*APITokenRecord, error) {
	if c.IsDegraded() {
		return c.cache.ListAllAPITokens()
	}
	if c.cacheTableFresh("api_tokens") {
		if value, err := c.cache.ListAllAPITokens(); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.ListAllAPITokens()
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.ListAllAPITokens()
	}
	return value, err
}

func (c *CachedDB) CountOwnerResources(owner string) (int64, error) {
	if c.IsDegraded() {
		return c.cache.CountOwnerResources(owner)
	}
	if c.cacheTableFresh("pastes") {
		if value, err := c.cache.CountOwnerResources(owner); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.CountOwnerResources(owner)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.CountOwnerResources(owner)
	}
	return value, err
}

func (c *CachedDB) ConsumeTokenViewNonce(nonce string, expires time.Time) (bool, error) {
	if c.IsDegraded() {
		return c.cache.ConsumeTokenViewNonce(nonce, expires)
	}
	value, err := c.remote.ConsumeTokenViewNonce(nonce, expires)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.ConsumeTokenViewNonce(nonce, expires)
	}
	if err == nil && value {
		c.reconcileAfterRemoteWrite()
	}
	return value, err
}

func (c *CachedDB) DeleteExpiredTokenViewNonces() (int64, error) {
	if c.IsDegraded() {
		return c.cache.DeleteExpiredTokenViewNonces()
	}
	count, err := c.remote.DeleteExpiredTokenViewNonces()
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.DeleteExpiredTokenViewNonces()
	}
	if err == nil && count > 0 {
		c.reconcileAfterRemoteWrite()
	}
	return count, err
}

func (c *CachedDB) GetServerState(key string) (string, bool, error) {
	if c.IsDegraded() {
		return c.cache.GetServerState(key)
	}
	if c.cacheTableFresh("server_state") {
		if value, found, err := c.cache.GetServerState(key); err == nil {
			return value, found, nil
		}
	}
	value, found, err := c.remote.GetServerState(key)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.GetServerState(key)
	}
	return value, found, err
}

func (c *CachedDB) CheckRateLimit(key string, now time.Time, limit int, window time.Duration) (bool, time.Duration, error) {
	if c.IsDegraded() {
		return c.checkRateLimitMemory(key, now, limit, window, true)
	}
	allowed, retry, err := c.remote.CheckRateLimit(key, now, limit, window)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.checkRateLimitMemory(key, now, limit, window, true)
	}
	return allowed, retry, err
}

func (c *CachedDB) RateLimitExceeded(key string, now time.Time, limit int, window time.Duration) (bool, error) {
	if c.IsDegraded() {
		allowed, _, err := c.checkRateLimitMemory(key, now, limit, window, false)
		return !allowed, err
	}
	exceeded, err := c.remote.RateLimitExceeded(key, now, limit, window)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		allowed, _, err := c.checkRateLimitMemory(key, now, limit, window, false)
		return !allowed, err
	}
	return exceeded, err
}

func (c *CachedDB) checkRateLimitMemory(key string, now time.Time, limit int, window time.Duration, consume bool) (bool, time.Duration, error) {
	if key == "" || limit <= 0 || window <= 0 {
		return false, 0, fmt.Errorf("invalid rate limit parameters")
	}
	c.rateMu.Lock()
	defer c.rateMu.Unlock()
	entry, exists := c.rateLimits[key]
	if !exists {
		entry.windowStart = now.Unix()
	}
	updated, allowed, retryAfter := advanceRateLimit(entry, now, limit, window)
	if consume && allowed {
		c.rateLimits[key] = updated
	}
	if !consume && !exists {
		return false, 0, nil
	}
	if len(c.rateLimits) > 100000 {
		cutoff := now.Add(-24 * time.Hour).Unix()
		for bucket, activity := range c.rateLimits {
			if activity.updatedAt < cutoff {
				delete(c.rateLimits, bucket)
			}
		}
		for len(c.rateLimits) > 100000 {
			oldestKey, oldestAt := "", int64(^uint64(0)>>1)
			for bucket, activity := range c.rateLimits {
				if activity.updatedAt < oldestAt {
					oldestKey, oldestAt = bucket, activity.updatedAt
				}
			}
			delete(c.rateLimits, oldestKey)
		}
	}
	if !allowed {
		return false, retryAfter, nil
	}
	return true, 0, nil
}

func (c *CachedDB) ExportAppSecrets() ([]AppSecretRecord, error) {
	if c.IsDegraded() || c.cacheTableFresh("app_secrets") {
		records, err := c.cache.ExportAppSecrets()
		if err != nil {
			return nil, err
		}
		for i := range records {
			plain, err := c.decryptMirrorSecret(records[i].Value)
			if err != nil {
				return nil, err
			}
			records[i].Value = plain
		}
		return records, nil
	}
	records, err := c.remote.ExportAppSecrets()
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.ExportAppSecrets()
	}
	return records, err
}

func (c *CachedDB) ImportAppSecrets(records []AppSecretRecord) error {
	if c.IsDegraded() {
		localRecords := append([]AppSecretRecord(nil), records...)
		for i := range localRecords {
			sealed, err := c.encryptMirrorSecret(localRecords[i].Value)
			if err != nil {
				return err
			}
			localRecords[i].Value = sealed
		}
		return c.cache.ImportAppSecrets(localRecords)
	}
	if err := c.remote.ImportAppSecrets(records); err != nil {
		if isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
			return c.ImportAppSecrets(records)
		}
		return err
	}
	c.reconcileAfterRemoteWrite()
	return nil
}

func (c *CachedDB) GetOwnerTokenByHashReadOnly(hash [32]byte) (*APITokenRecord, error) {
	if c.IsDegraded() {
		return c.cache.GetOwnerTokenByHashReadOnly(hash)
	}
	if c.cacheTableFresh("api_tokens") {
		if value, err := c.cache.GetOwnerTokenByHashReadOnly(hash); err == nil {
			return value, nil
		}
	}
	value, err := c.remote.GetOwnerTokenByHashReadOnly(hash)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.GetOwnerTokenByHashReadOnly(hash)
	}
	return value, err
}

func (c *CachedDB) SearchOwnerPastes(owner string, page, limit int, search, sortBy, order string, types ...string) ([]model.PasteListItem, int, error) {
	if c.IsDegraded() {
		return c.cache.SearchOwnerPastes(owner, page, limit, search, sortBy, order, types...)
	}
	if c.cacheTableFresh("pastes") {
		if items, total, err := c.cache.SearchOwnerPastes(owner, page, limit, search, sortBy, order, types...); err == nil {
			return items, total, nil
		}
	}
	items, total, err := c.remote.SearchOwnerPastes(owner, page, limit, search, sortBy, order, types...)
	if err != nil && isRemoteConnectionError(err) && c.SetDegraded(true) == nil {
		return c.cache.SearchOwnerPastes(owner, page, limit, search, sortBy, order, types...)
	}
	return items, total, err
}

func (c *CachedDB) ReencryptTokens(fn func(string) (string, error)) (int, int, error) {
	if c.IsDegraded() {
		return 0, 0, fmt.Errorf("secret rotation is unavailable while the remote database is unreachable")
	}
	updated, skipped, err := c.remote.ReencryptTokens(fn)
	if err != nil && isRemoteConnectionError(err) {
		_ = c.SetDegraded(true)
		return 0, 0, fmt.Errorf("secret rotation is unavailable while the remote database is unreachable")
	}
	if err == nil && updated > 0 {
		c.reconcileAfterRemoteWrite()
	}
	return updated, skipped, err
}

func (c *CachedDB) ReencryptSecurityReports(fn func([]byte) ([]byte, error)) (int, int, error) {
	if c.IsDegraded() {
		return 0, 0, fmt.Errorf("secret rotation is unavailable while the remote database is unreachable")
	}
	updated, skipped, err := c.remote.ReencryptSecurityReports(fn)
	if err != nil && isRemoteConnectionError(err) {
		_ = c.SetDegraded(true)
		return 0, 0, fmt.Errorf("secret rotation is unavailable while the remote database is unreachable")
	}
	if err == nil && updated > 0 {
		c.reconcileAfterRemoteWrite()
	}
	return updated, skipped, err
}

func (c *CachedDB) ReencryptPGPSecurityReports(fn func([]byte) ([]byte, error)) (int, error) {
	if c.IsDegraded() {
		return 0, fmt.Errorf("secret rotation is unavailable while the remote database is unreachable")
	}
	updated, err := c.remote.ReencryptPGPSecurityReports(fn)
	if err != nil && isRemoteConnectionError(err) {
		_ = c.SetDegraded(true)
		return 0, fmt.Errorf("secret rotation is unavailable while the remote database is unreachable")
	}
	if err == nil && updated > 0 {
		c.reconcileAfterRemoteWrite()
	}
	return updated, err
}

func (c *CachedDB) RotatePGPSecurityKeypair(fn func([]byte) ([]byte, error), keypair *SecurityKeypair) (int, error) {
	if c.IsDegraded() {
		return 0, fmt.Errorf("secret rotation is unavailable while the remote database is unreachable")
	}
	updated, err := c.remote.RotatePGPSecurityKeypair(fn, keypair)
	if err != nil && isRemoteConnectionError(err) {
		_ = c.SetDegraded(true)
		return 0, fmt.Errorf("secret rotation is unavailable while the remote database is unreachable")
	}
	if err == nil {
		c.reconcileAfterRemoteWrite()
	}
	return updated, err
}
