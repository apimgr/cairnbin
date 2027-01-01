package database

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

type migrationStep struct {
	specVersion string
	apply       func(context.Context) error
}

var migrationSteps = []migrationStep{}

func runMigrations(ctx context.Context, installedVersion string, steps []migrationStep, record func(context.Context, string) error) error {
	if len(steps) == 0 {
		return nil
	}
	if record == nil {
		return fmt.Errorf("migration version recorder is unavailable")
	}
	previous := ""
	for index, step := range steps {
		if _, err := time.Parse("200601021504", step.specVersion); err != nil {
			return fmt.Errorf("migration %d has invalid specification version %q", index+1, step.specVersion)
		}
		if previous != "" && step.specVersion <= previous {
			return fmt.Errorf("migration steps are not in ascending specification-version order at %q", step.specVersion)
		}
		previous = step.specVersion
		if step.apply == nil {
			return fmt.Errorf("migration %s has no operation", step.specVersion)
		}
		if step.specVersion <= installedVersion {
			continue
		}
		if err := step.apply(ctx); err != nil {
			return fmt.Errorf("apply migration %s: %w", step.specVersion, err)
		}
		if err := record(ctx, step.specVersion); err != nil {
			return fmt.Errorf("record migration %s: %w", step.specVersion, err)
		}
		installedVersion = step.specVersion
	}
	return nil
}

func runDatabaseMigrations(ctx context.Context, db *sql.DB, driver string, steps []migrationStep) error {
	if len(steps) == 0 {
		return nil
	}
	var installedVersion string
	query := adaptSQLDialect("SELECT value FROM "+qualifiedTableName("server_state", driver)+" WHERE key='spec_version'", driver)
	if err := db.QueryRowContext(ctx, query).Scan(&installedVersion); err != nil && err != sql.ErrNoRows {
		return fmt.Errorf("read installed specification version for migrations: %w", err)
	}
	record := func(ctx context.Context, version string) error {
		update := adaptSQLDialect("UPDATE "+qualifiedTableName("server_state", driver)+" SET value=?, updated_at=CURRENT_TIMESTAMP WHERE key='spec_version'", driver)
		result, err := db.ExecContext(ctx, update, version)
		if err != nil {
			return fmt.Errorf("update installed specification version: %w", err)
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("check installed specification version update: %w", err)
		}
		if changed > 0 {
			return nil
		}
		insert := adaptSQLDialect("INSERT INTO "+qualifiedTableName("server_state", driver)+"(key,value) VALUES('spec_version',?)", driver)
		if _, err := db.ExecContext(ctx, insert, version); err != nil {
			return fmt.Errorf("insert installed specification version: %w", err)
		}
		return nil
	}
	return runMigrations(ctx, installedVersion, steps, record)
}
