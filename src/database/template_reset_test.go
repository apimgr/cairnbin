package database

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/config"
)

func TestAppResetMatchesProjectSpec(t *testing.T) {
	spec, err := os.ReadFile(filepath.Join("..", "..", "SPEC.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := strings.SplitN(string(spec), "## App reset", 2)
	if len(section) != 2 {
		t.Fatal("SPEC.md has no App reset section")
	}
	configured := strings.Contains(section[1], "app_reset: true")
	if configured != AppReset {
		t.Fatalf("AppReset = %t, SPEC.md enables reset = %t", AppReset, configured)
	}
	if config.AppReset != AppReset {
		t.Fatalf("config.AppReset = %t, database.AppReset = %t", config.AppReset, AppReset)
	}
	cutoff := ""
	for _, line := range strings.Split(section[1], "\n") {
		key, value, ok := strings.Cut(line, ":")
		if ok && strings.TrimSpace(key) == "reset_cutoff" {
			cutoff = strings.TrimSpace(value)
			break
		}
	}
	if cutoff != config.ResetCutoff {
		t.Fatalf("config reset cutoff = %q, SPEC.md: %q", config.ResetCutoff, cutoff)
	}
	if cutoff != AppResetCutoff {
		t.Fatalf("database reset cutoff = %q, SPEC.md: %q", AppResetCutoff, cutoff)
	}
	ai, err := os.ReadFile(filepath.Join("..", "..", "AI.md"))
	if err != nil {
		t.Fatal(err)
	}
	const titlePrefix = "# {PROJECT_NAME} GO API Specification - 0.0."
	title := strings.SplitN(string(ai), "\n", 2)[0]
	if version := strings.TrimPrefix(title, titlePrefix); version == title || version != AppSpecVersion {
		t.Fatalf("AppSpecVersion = %q, AI.md title version = %q", AppSpecVersion, version)
	}
}

func TestEffectiveDatabaseSpecVersionDefersFutureResetCutoff(t *testing.T) {
	cutoff := "202701010000"
	beforeCutoff := time.Date(2026, time.December, 31, 23, 59, 0, 0, time.UTC)
	afterCutoff := beforeCutoff.Add(time.Minute)
	if got := effectiveDatabaseSpecVersion("202612311520", cutoff, true, beforeCutoff); got != "202612311520" {
		t.Fatalf("database spec version before future cutoff = %q", got)
	}
	if got := effectiveDatabaseSpecVersion("202612311520", cutoff, true, afterCutoff); got != cutoff {
		t.Fatalf("database spec version after cutoff = %q", got)
	}
	if got := effectiveDatabaseSpecVersion("202612311520", cutoff, false, afterCutoff); got != "202612311520" {
		t.Fatalf("database spec version with reset disabled = %q", got)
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

func TestResetIfOutdatedDatabaseStopsWhenCacheClearFails(t *testing.T) {
	db := openTemplateResetTestDB(t)
	if _, err := db.Exec(`CREATE TABLE pastes (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE server_state (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	cacheErr := errors.New("cache unavailable")
	err := resetIfOutdatedDatabaseWithCache(context.Background(), db, "sqlite", func(context.Context) error {
		return cacheErr
	})
	if !errors.Is(err, cacheErr) {
		t.Fatalf("resetIfOutdatedDatabaseWithCache error = %v, want %v", err, cacheErr)
	}
	var tables int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='pastes'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 1 {
		t.Fatal("outdated pastes table was dropped after cache clear failed")
	}
}

func TestResetIfOutdatedDatabaseContinuesWhenCacheIsUnreachable(t *testing.T) {
	db := openTemplateResetTestDB(t)
	if _, err := db.Exec(`CREATE TABLE pastes (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE server_state (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	err := resetIfOutdatedDatabaseWithCache(context.Background(), db, "sqlite", func(context.Context) error {
		return CacheUnavailable(errors.New("cache offline"))
	})
	if err != nil {
		t.Fatalf("resetIfOutdatedDatabaseWithCache: %v", err)
	}
	var tables int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='pastes'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Fatal("outdated pastes table remains after unreachable-cache reset")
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
	if _, err := db.Exec(`INSERT INTO server_state(key,value) VALUES ('spec_version', ?)`, AppSpecVersion); err != nil {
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

func TestNormalDatabaseOpenDoesNotRunStartupReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.db")
	db, err := NewDatabase("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreatePaste(cacheTestPaste("maintenance-preserved")); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = NewDatabase("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	paste, err := db.GetPasteByID("maintenance-preserved")
	if err != nil || paste == nil {
		t.Fatalf("normal database reopen = %#v, %v; want stored paste", paste, err)
	}
}

func openTemplateResetTestDB(t *testing.T) *sql.DB {
	t.Helper()
	databaseResetVersion.Store(nil)
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}
