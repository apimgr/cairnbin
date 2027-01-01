package database

import (
	"context"
	"errors"
	"testing"
)

func TestRunMigrationsFixture(t *testing.T) {
	var applied []string
	var recorded []string
	steps := []migrationStep{
		{specVersion: "202601010000", apply: func(context.Context) error { applied = append(applied, "202601010000"); return nil }},
		{specVersion: "202602010000", apply: func(context.Context) error { applied = append(applied, "202602010000"); return nil }},
	}
	record := func(_ context.Context, version string) error {
		recorded = append(recorded, version)
		return nil
	}
	if err := runMigrations(context.Background(), "202512010000", steps, record); err != nil {
		t.Fatalf("runMigrations: %v", err)
	}
	if len(applied) != 2 || len(recorded) != 2 || applied[0] != recorded[0] || applied[1] != recorded[1] {
		t.Fatalf("applied = %#v, recorded = %#v", applied, recorded)
	}
	if err := runMigrations(context.Background(), "202602010000", steps, record); err != nil {
		t.Fatalf("runMigrations on current record: %v", err)
	}
	if len(applied) != 2 || len(recorded) != 2 {
		t.Fatalf("completed migrations ran again: applied=%#v recorded=%#v", applied, recorded)
	}
}

func TestRunMigrationsRetriesUnrecordedFailure(t *testing.T) {
	applyErr := errors.New("fixture failure")
	recorded := false
	step := migrationStep{specVersion: "202601010000", apply: func(context.Context) error { return applyErr }}
	err := runMigrations(context.Background(), "", []migrationStep{step}, func(context.Context, string) error {
		recorded = true
		return nil
	})
	if !errors.Is(err, applyErr) || recorded {
		t.Fatalf("error = %v, recorded = %t", err, recorded)
	}
}

func TestRunEmptyMigrationListDoesNothing(t *testing.T) {
	called := false
	if err := runMigrations(context.Background(), "", migrationSteps, func(context.Context, string) error {
		called = true
		return nil
	}); err != nil {
		t.Fatalf("runMigrations: %v", err)
	}
	if called {
		t.Fatal("empty migration list wrote a specification version")
	}
}

func TestRunDatabaseMigrationsRecordsCompletedStep(t *testing.T) {
	db := openTemplateResetTestDB(t)
	if _, err := db.Exec(`CREATE TABLE server_state (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO server_state(key, value) VALUES ('spec_version', '202512010000')`); err != nil {
		t.Fatal(err)
	}
	applied := 0
	steps := []migrationStep{{
		specVersion: "202601010000",
		apply: func(context.Context) error {
			applied++
			return nil
		},
	}}
	if err := runDatabaseMigrations(context.Background(), db, "sqlite", steps); err != nil {
		t.Fatalf("runDatabaseMigrations: %v", err)
	}
	var version string
	if err := db.QueryRow(`SELECT value FROM server_state WHERE key='spec_version'`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if applied != 1 || version != steps[0].specVersion {
		t.Fatalf("migration applied %d times and recorded %q", applied, version)
	}
	if err := runDatabaseMigrations(context.Background(), db, "sqlite", steps); err != nil {
		t.Fatalf("runDatabaseMigrations on current record: %v", err)
	}
	if applied != 1 {
		t.Fatalf("completed migration ran again: applied %d times", applied)
	}
}
