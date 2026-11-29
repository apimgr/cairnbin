package database

import (
	"context"
	"fmt"
	"time"
)

type ConnectionProbe interface {
	CheckConnection(context.Context) error
}

func (s *SQLiteDB) CheckConnection(parent context.Context) error {
	if failure := s.schemaErr.Load(); failure != nil {
		return fmt.Errorf("schema migration pending: %w", failure.err)
	}
	if !s.schemaReady.Load() {
		return fmt.Errorf("database schema migration is pending")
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
	if _, err := s.db.ExecContext(ctx, "UPDATE pastes SET id = id WHERE 0"); err != nil {
		return fmt.Errorf("write probe: %w", err)
	}
	return nil
}
