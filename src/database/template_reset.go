package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

const AppReset = true
const AppResetCutoff = "202701010102"
const AppSpecVersion = "202701010244"

var databaseResetVersion atomic.Pointer[string]

type cacheUnavailableError struct{ err error }

func (e *cacheUnavailableError) Error() string { return e.err.Error() }
func (e *cacheUnavailableError) Unwrap() error { return e.err }

// CacheUnavailable marks a cache connection failure that does not block reset.
func CacheUnavailable(err error) error {
	return &cacheUnavailableError{err: err}
}

var managedDatabaseTables = []string{
	"security_pgp_key_metadata",
	"security_thanks",
	"security_reports",
	"token_view_nonces",
	"api_tokens",
	"scheduler_history",
	"scheduler_tasks",
	"rate_limits",
	"audit_log",
	"backups",
	"ip_blocks",
	"pastes",
	"owners",
	"app_secrets",
	"server_state",
}

func resetIfOutdatedDatabase(ctx context.Context, db *sql.DB, driver string) error {
	return resetIfOutdatedDatabaseWithCache(ctx, db, driver, nil)
}

func resetIfOutdatedDatabaseWithCache(ctx context.Context, db *sql.DB, driver string, clearCache func(context.Context) error) error {
	if !AppReset {
		return nil
	}
	installed := false
	for _, table := range managedDatabaseTables {
		var count int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+qualifiedTableName(table, driver)).Scan(&count); err == nil {
			installed = true
			break
		}
	}
	if !installed {
		return nil
	}

	recorded := ""
	query := adaptSQLDialect("SELECT value FROM "+qualifiedTableName("server_state", driver)+" WHERE key='spec_version'", driver)
	if err := db.QueryRowContext(ctx, query).Scan(&recorded); err != nil && err != sql.ErrNoRows {
		recorded = ""
	}
	recorded = strings.TrimSpace(recorded)
	if specVersionAtOrAfterDatabaseCutoff(recorded) {
		return nil
	}
	if clearCache != nil {
		if err := clearCache(ctx); err != nil {
			var unavailable *cacheUnavailableError
			if errors.As(err, &unavailable) {
				log.Printf("WARN: app reset could not reach the application cache: %v", err)
			} else {
				return fmt.Errorf("app reset could not remove application cache keys: %w", err)
			}
		}
	}

	for _, table := range managedDatabaseTables {
		statement := "DROP TABLE IF EXISTS " + qualifiedTableName(table, driver)
		if err := schemaExec(ctx, db, driver, statement); err != nil {
			return err
		}
	}
	version := recorded
	databaseResetVersion.Store(&version)
	return nil
}

func qualifiedTableName(table, driver string) string {
	name := databaseObjectName(table, driver)
	if normalizeDriver(driver) == "sqlserver" {
		return "dbo." + name
	}
	return name
}

func specVersionAtOrAfterDatabaseCutoff(version string) bool {
	if _, err := time.Parse("200601021504", version); err != nil {
		return false
	}
	return version >= currentDatabaseSpecVersion(time.Now().UTC())
}

func currentDatabaseSpecVersion(now time.Time) string {
	return effectiveDatabaseSpecVersion(AppSpecVersion, AppResetCutoff, AppReset, now)
}

func effectiveDatabaseSpecVersion(specVersion, resetCutoff string, resetEnabled bool, now time.Time) string {
	if !resetEnabled || resetCutoff <= specVersion {
		return specVersion
	}
	if _, err := time.Parse("200601021504", resetCutoff); err != nil || now.UTC().Format("200601021504") < resetCutoff {
		return specVersion
	}
	return resetCutoff
}

// DatabaseResetVersion returns the version recorded before the current
// database was reset. The value is consumed by startup for its single warning.
func DatabaseResetVersion() (string, bool) {
	version := databaseResetVersion.Swap(nil)
	if version == nil {
		return "", false
	}
	return *version, true
}

// ReadSQLiteSpecVersion reads the cutoff marker without creating a
// database or changing its schema.
func ReadSQLiteSpecVersion(path string) (exists bool, version string, err error) {
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return false, "", nil
		}
		return false, "", err
	}
	dsn := (&url.URL{Scheme: "file", Path: path}).String() + "?mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return true, "", err
	}
	defer func() { _ = db.Close() }()
	var tableCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='server_state'`).Scan(&tableCount); err != nil {
		return true, "", err
	}
	if tableCount == 0 {
		return true, "", nil
	}
	if err := db.QueryRow(`SELECT value FROM server_state WHERE key='spec_version'`).Scan(&version); err != nil {
		if err == sql.ErrNoRows {
			return true, "", nil
		}
		return true, "", err
	}
	return true, strings.TrimSpace(version), nil
}
