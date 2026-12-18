package database_test

import (
	"testing"
	"time"
)

func TestAuditMirrorRetentionDeletesOnlyRowsBeforeCutoff(t *testing.T) {
	db := newTestDB(t)
	mirror, ok := db.(interface {
		InsertAuditMirror(int64, string, string, string, string, string, string, string, bool) error
	})
	if !ok {
		t.Fatal("database does not implement the audit mirror")
	}
	old := time.Now().UTC().Add(-48 * time.Hour)
	current := time.Now().UTC()
	if err := mirror.InsertAuditMirror(old.Unix(), "info", "test", "old", "", "", "", "{}", true); err != nil {
		t.Fatal(err)
	}
	if err := mirror.InsertAuditMirror(current.Unix(), "info", "test", "current", "", "", "", "{}", true); err != nil {
		t.Fatal(err)
	}
	retention, ok := db.(interface {
		DeleteAuditMirrorBefore(time.Time) (int64, error)
	})
	if !ok {
		t.Fatal("database does not support audit mirror retention")
	}
	deleted, err := retention.DeleteAuditMirrorBefore(time.Now().UTC().Add(-24 * time.Hour))
	if err != nil || deleted != 1 {
		t.Fatalf("deleted audit rows = %d, %v; want only the old row", deleted, err)
	}
}
