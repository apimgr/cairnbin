package database

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppResetMatchesProjectSpec(t *testing.T) {
	spec, err := os.ReadFile(filepath.Join("..", "..", "SPEC.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := strings.SplitN(string(spec), "## App reset", 2)
	configured := len(section) == 2 && strings.Contains(section[1], "app_reset: true")
	if configured != AppReset {
		t.Fatalf("AppReset = %t, SPEC.md enables reset = %t", AppReset, configured)
	}
}

func TestResetIfOutdatedDatabaseHonorsAppReset(t *testing.T) {
	db := openTemplateResetTestDB(t)
	if _, err := db.Exec(`CREATE TABLE pastes (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE server_state (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO pastes(id) VALUES ('old-data')`); err != nil {
		t.Fatal(err)
	}

	if err := resetIfOutdatedDatabase(context.Background(), db, "sqlite"); err != nil {
		t.Fatalf("resetIfOutdatedDatabase: %v", err)
	}
	var tables int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='pastes'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if AppReset {
		if tables != 0 {
			t.Fatal("outdated pastes table remains")
		}
		if version, ok := DatabaseResetVersion(); !ok || version != "" {
			t.Fatalf("database reset record = %q, %t", version, ok)
		}
	} else {
		if tables != 1 {
			t.Fatal("database changed while app_reset is disabled")
		}
		if _, ok := DatabaseResetVersion(); ok {
			t.Fatal("disabled database reset reported a reset")
		}
	}
}

func TestResetIfOutdatedDatabaseClearsCacheBeforeDroppingTables(t *testing.T) {
	db := openTemplateResetTestDB(t)
	if _, err := db.Exec(`CREATE TABLE pastes (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE server_state (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	clearedBeforeDrop := false
	err := resetIfOutdatedDatabaseWithCache(context.Background(), db, "sqlite", func(context.Context) error {
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pastes`).Scan(&count); err != nil {
			return err
		}
		clearedBeforeDrop = count == 0
		return nil
	})
	if err != nil {
		t.Fatalf("resetIfOutdatedDatabaseWithCache: %v", err)
	}
	if !clearedBeforeDrop {
		t.Fatal("cache clearing callback did not run before table drop")
	}
	if version, ok := DatabaseResetVersion(); !ok || version != "" {
		t.Fatalf("database reset version = %q, %t", version, ok)
	}
}

func TestResetIfOutdatedDatabaseKeepsCurrentVersion(t *testing.T) {
	db := openTemplateResetTestDB(t)
	if _, err := db.Exec(`CREATE TABLE pastes (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE server_state (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO server_state(key,value) VALUES ('template_version', ?)`, AppResetCutoff); err != nil {
		t.Fatal(err)
	}

	if err := resetIfOutdatedDatabase(context.Background(), db, "sqlite"); err != nil {
		t.Fatalf("resetIfOutdatedDatabase: %v", err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pastes`).Scan(&count); err != nil {
		t.Fatalf("pastes table was removed: %v", err)
	}
	if _, ok := DatabaseResetVersion(); ok {
		t.Fatal("current database reported a reset")
	}
}

func TestResetIfOutdatedDatabaseLeavesFreshDatabaseAlone(t *testing.T) {
	db := openTemplateResetTestDB(t)
	if err := resetIfOutdatedDatabase(context.Background(), db, "sqlite"); err != nil {
		t.Fatalf("resetIfOutdatedDatabase: %v", err)
	}
	if _, ok := DatabaseResetVersion(); ok {
		t.Fatal("fresh database reported a reset")
	}
}

func openTemplateResetTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}
