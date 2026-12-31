package database

import (
	"context"
	"os"
	"testing"

	"github.com/apimgr/cairnbin/src/model"
)

func TestRemoteDatabaseIntegration(t *testing.T) {
	driver := os.Getenv("CAIRNBIN_TEST_DB_DRIVER")
	dsn := os.Getenv("CAIRNBIN_TEST_DB_URL")
	token := os.Getenv("CAIRNBIN_TEST_DB_TOKEN")
	if driver == "" || dsn == "" {
		t.Skip("remote database integration environment is not configured")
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
