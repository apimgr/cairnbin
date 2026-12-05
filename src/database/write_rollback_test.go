package database

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestWriteRollsBackAfterCallbackAndCommitFailures(t *testing.T) {
	db, err := newSQLiteDB(filepath.Join(t.TempDir(), "rollback.db"), DefaultPool())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.db.ExecContext(t.Context(), `
		CREATE TABLE rollback_parent (id INTEGER PRIMARY KEY);
		CREATE TABLE rollback_child (
			parent_id INTEGER,
			FOREIGN KEY(parent_id) REFERENCES rollback_parent(id)
			DEFERRABLE INITIALLY DEFERRED
		)`); err != nil {
		t.Fatalf("create rollback fixtures: %v", err)
	}

	callbackFailure := errors.New("callback failed")
	if err := db.Write(context.Background(), func(tx WriteTx) error {
		if _, err := tx.ExecContext(context.Background(), `INSERT INTO rollback_parent(id) VALUES (1)`); err != nil {
			return err
		}
		return callbackFailure
	}); !errors.Is(err, callbackFailure) {
		t.Fatalf("callback write error = %v, want %v", err, callbackFailure)
	}
	if err := db.Write(context.Background(), func(tx WriteTx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO rollback_child(parent_id) VALUES (999)`)
		return err
	}); err == nil {
		t.Fatal("deferred foreign-key commit unexpectedly succeeded")
	}
	if err := db.Write(context.Background(), func(tx WriteTx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO rollback_parent(id) VALUES (2)`)
		return err
	}); err != nil {
		t.Fatalf("write after callback and commit failures: %v", err)
	}
	var count int
	if err := db.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM rollback_parent`).Scan(&count); err != nil {
		t.Fatalf("count rollback parents: %v", err)
	}
	if count != 1 {
		t.Fatalf("committed parent rows = %d, want only the final successful write", count)
	}
}
