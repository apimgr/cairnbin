package database

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/model"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
)

func TestRemoteDatabaseIntegration(t *testing.T) {
	driver := os.Getenv("CAIRNBIN_TEST_DB_DRIVER")
	dsn := os.Getenv("CAIRNBIN_TEST_DB_URL")
	token := os.Getenv("CAIRNBIN_TEST_DB_TOKEN")
	if driver == "" || dsn == "" {
		t.Skip("remote database integration environment is not configured")
	}
	if err := seedLegacySecurityKeypair(driver, dsn); err != nil {
		t.Fatalf("seed project legacy schema: %v", err)
	}

	pool := PoolConfig{MaxOpen: 3, MaxIdle: 1}
	opened, err := NewDatabaseWithToken(driver, dsn, token, pool)
	if err != nil {
		t.Fatalf("open remote database: %v", err)
	}
	db, ok := opened.(*SQLiteDB)
	if !ok {
		t.Fatalf("database type = %T, want *SQLiteDB", opened)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})
	if err := db.Ping(); err != nil {
		t.Fatalf("ping remote database: %v", err)
	}
	probe, ok := any(db).(ConnectionProbe)
	if !ok {
		t.Fatal("remote database does not expose the connection and integrity probe")
	}
	if err := probe.CheckConnection(context.Background()); err != nil {
		t.Fatalf("check remote database integrity and schema: %v", err)
	}
	if got := db.db.Stats().MaxOpenConnections; got != pool.MaxOpen {
		t.Fatalf("pool maximum = %d, want %d", got, pool.MaxOpen)
	}
	legacy, err := db.GetSecurityKeypair()
	if err != nil || legacy == nil || legacy.Fingerprint != "AABBCC" || !legacy.Revoked {
		t.Fatalf("legacy keypair migration = %+v, err=%v", legacy, err)
	}

	paste := &model.Paste{ID: "remote-integration-paste", Title: "Remote integration", Content: "stored remotely", Visibility: model.VisibilityPublic}
	if err := db.CreatePaste(paste); err != nil {
		t.Fatalf("create paste: %v", err)
	}
	got, err := db.GetPasteByID(paste.ID)
	if err != nil || got == nil {
		t.Fatalf("read paste: value=%v err=%v", got, err)
	}
	if got.Title != paste.Title || got.Content != paste.Content {
		t.Fatalf("stored paste = %+v", got)
	}
	if err := db.DeletePaste(paste.ID); err != nil {
		t.Fatalf("delete paste: %v", err)
	}
	got, err = db.GetPasteByID(paste.ID)
	if err != nil || got != nil {
		t.Fatalf("deleted paste = %v, err=%v", got, err)
	}
	reopened, err := NewDatabaseWithToken(driver, dsn, token, pool)
	if err != nil {
		t.Fatalf("re-open after schema creation: %v", err)
	}
	defer func() {
		if err := reopened.Close(); err != nil {
			t.Errorf("close reopened database: %v", err)
		}
	}()
	if err := reopened.Ping(); err != nil {
		t.Fatalf("ping reopened database: %v", err)
	}
}

func seedLegacySecurityKeypair(driver, dsn string) (result error) {
	var raw *sql.DB
	var err error
	switch driver {
	case "libsql", "turso":
		raw, err = openLibSQL(dsn, os.Getenv("CAIRNBIN_TEST_DB_TOKEN"))
	case "pgx", "postgres", "postgresql":
		cfg, parseErr := pgx.ParseConfig(dsn)
		if parseErr != nil {
			return parseErr
		}
		raw = stdlib.OpenDB(*cfg)
	case "mysql", "mariadb":
		cfg, parseErr := mysql.ParseDSN(dsn)
		if parseErr != nil {
			return parseErr
		}
		connector, connectorErr := mysql.NewConnector(cfg)
		if connectorErr != nil {
			return connectorErr
		}
		raw = sql.OpenDB(connector)
	case "sqlserver", "mssql":
		cfg, parseErr := msdsn.Parse(dsn)
		if parseErr != nil {
			return parseErr
		}
		raw = sql.OpenDB(mssql.NewConnectorConfig(cfg))
	default:
		return nil
	}
	if err != nil {
		return err
	}
	defer func() {
		if err := raw.Close(); err != nil {
			if result == nil {
				result = err
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := raw.PingContext(ctx); err != nil {
		return err
	}
	table := "srv_security_keypair"
	if driver == "libsql" || driver == "turso" {
		table = "security_keypair"
	}
	if driver == "sqlserver" || driver == "mssql" {
		table = "dbo.srv_security_keypair"
	}
	columnTypes := `fingerprint TEXT NOT NULL, created_at DATETIME NOT NULL,
		expires_at DATETIME NULL, last_rotated_at DATETIME NULL,
		keyservers_published TEXT NOT NULL, revoked INTEGER NOT NULL`
	switch driver {
	case "pgx", "postgres", "postgresql":
		columnTypes = `fingerprint TEXT NOT NULL, created_at TIMESTAMP NOT NULL,
			expires_at TIMESTAMP NULL, last_rotated_at TIMESTAMP NULL,
			keyservers_published TEXT NOT NULL, revoked BOOLEAN NOT NULL`
	case "mysql", "mariadb":
		columnTypes = `fingerprint VARCHAR(255) NOT NULL, created_at DATETIME NOT NULL,
			expires_at DATETIME NULL, last_rotated_at DATETIME NULL,
			keyservers_published TEXT NOT NULL, revoked BOOLEAN NOT NULL`
	case "sqlserver", "mssql":
		columnTypes = `fingerprint NVARCHAR(255) NOT NULL, created_at DATETIME2 NOT NULL,
			expires_at DATETIME2 NULL, last_rotated_at DATETIME2 NULL,
			keyservers_published NVARCHAR(MAX) NOT NULL, revoked BIT NOT NULL`
	}
	if _, err := raw.ExecContext(ctx, `CREATE TABLE `+table+` (id INTEGER PRIMARY KEY, `+columnTypes+`)`); err != nil {
		return err
	}
	if driver == "pgx" || driver == "postgres" || driver == "postgresql" {
		_, err = raw.ExecContext(ctx, `INSERT INTO `+table+` VALUES (1, 'AABBCC', '2025-03-04 05:06:07+00', NULL, NULL, '', TRUE)`)
	} else {
		_, err = raw.ExecContext(ctx, `INSERT INTO `+table+` VALUES (1, 'AABBCC', '2025-03-04 05:06:07', NULL, NULL, '', 1)`)
	}
	return err
}
