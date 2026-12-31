package database

import (
	"context"
	"database/sql"
	"fmt"
)

func sqliteTableColumns(ctx context.Context, db *sql.DB, table, driver string) (map[string]bool, error) {
	statement := `PRAGMA table_info(` + table + `)`
	if isRemoteDriver(driver) && driver != "libsql" && driver != "turso" {
		statement = `SELECT column_name FROM information_schema.columns WHERE table_name = ?`
		if normalizeDriver(driver) == "pgx" {
			statement += ` AND table_schema = current_schema()`
		}
		if normalizeDriver(driver) == "sqlserver" {
			statement += ` AND table_schema = 'dbo'`
		}
	}
	var args []any
	if isRemoteDriver(driver) && normalizeDriver(driver) != "libsql" {
		args = append(args, databaseObjectName(table, driver))
	}
	rows, err := db.QueryContext(ctx, rewriteDatabaseIdentifiers(statement, driver), args...)
	if err != nil {
		return nil, fmt.Errorf("database schema table %s statement %q: %w", table, statement, err)
	}
	defer func() { _ = rows.Close() }()
	columns := make(map[string]bool)
	for rows.Next() {
		if isRemoteDriver(driver) && normalizeDriver(driver) != "libsql" {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, fmt.Errorf("database schema table %s statement %q: %w", table, statement, err)
			}
			columns[name] = true
			continue
		}
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			return nil, fmt.Errorf("database schema table %s statement %q: %w", table, statement, err)
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("database schema table %s statement %q: %w", table, statement, err)
	}
	return columns, nil
}
