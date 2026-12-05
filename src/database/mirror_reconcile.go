package database

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

func quotedColumnList(columns []string) string {
	quoted := make([]string, len(columns))
	for i, column := range columns {
		quoted[i] = quoteIdentifier(column)
	}
	return strings.Join(quoted, ",")
}

func mirrorKeyHash(values []any) string {
	data, _ := json.Marshal(values)
	return string(data)
}

func deleteMissingMirrorRows(ctx context.Context, tx WriteTx, table struct {
	name       string
	remote     string
	columns    []string
	keyColumns []string
	remoteKeys map[string][]any
	full       bool
	rows       [][]any
}) error {
	quoted := quoteIdentifier(table.name)
	rows, err := tx.QueryContext(ctx, `SELECT `+quotedColumnList(table.keyColumns)+` FROM `+quoted)
	if err != nil {
		return fmt.Errorf("read local keys for %q: %w", table.name, err)
	}
	var missing [][]any
	for rows.Next() {
		key := make([]any, len(table.keyColumns))
		destinations := make([]any, len(table.keyColumns))
		for i := range key {
			destinations[i] = &key[i]
		}
		if err := rows.Scan(destinations...); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan local key for %q: %w", table.name, err)
		}
		if _, exists := table.remoteKeys[mirrorKeyHash(key)]; !exists {
			missing = append(missing, key)
		}
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("finish local keys for %q: %w", table.name, err)
	}
	where := make([]string, len(table.keyColumns))
	for i, column := range table.keyColumns {
		where[i] = quoteIdentifier(column) + "=?"
	}
	for _, key := range missing {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+quoted+` WHERE `+strings.Join(where, " AND "), key...); err != nil {
			return fmt.Errorf("delete stale row from %q: %w", table.name, err)
		}
	}
	return nil
}
