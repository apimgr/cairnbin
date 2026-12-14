package database

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/model"
)

func TestTemporaryIPBlocksPersistAndExpire(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.db")
	now := time.Date(2026, time.January, 5, 12, 0, 0, 0, time.UTC)
	db, err := NewDatabase("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	store, ok := db.(TemporaryIPBlockStore)
	if !ok {
		t.Fatal("database does not implement temporary IP block storage")
	}
	activeExpiry := now.Add(time.Hour)
	active := model.IPBlock{
		IP:           "203.0.113.20",
		Type:         model.BlockTypeTemporary,
		Reason:       "request flood",
		BlockedAt:    now,
		ExpiresAt:    &activeExpiry,
		OffenseCount: 3,
		AutoBlocked:  true,
	}
	expiredExpiry := now.Add(-time.Minute)
	expired := model.IPBlock{
		IP:           "203.0.113.21",
		Type:         model.BlockTypeTemporary,
		Reason:       "request flood",
		BlockedAt:    now.Add(-2 * time.Hour),
		ExpiresAt:    &expiredExpiry,
		OffenseCount: 1,
		AutoBlocked:  true,
	}
	if err := store.UpsertTemporaryIPBlock(active); err != nil {
		t.Fatalf("store active block: %v", err)
	}
	if err := store.UpsertTemporaryIPBlock(expired); err != nil {
		t.Fatalf("store expired block: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = NewDatabase("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, ok = db.(TemporaryIPBlockStore)
	if !ok {
		t.Fatal("reopened database does not implement temporary IP block storage")
	}
	blocks, err := store.LoadTemporaryIPBlocks(now)
	if err != nil {
		t.Fatalf("load persisted blocks: %v", err)
	}
	if len(blocks) != 1 || blocks[0].IP != active.IP || blocks[0].Reason != active.Reason ||
		!blocks[0].BlockedAt.Equal(active.BlockedAt) || blocks[0].ExpiresAt == nil ||
		!blocks[0].ExpiresAt.Equal(*active.ExpiresAt) || blocks[0].OffenseCount != active.OffenseCount ||
		blocks[0].Type != model.BlockTypeTemporary || !blocks[0].AutoBlocked {
		t.Fatalf("loaded blocks = %#v, want %#v", blocks, []model.IPBlock{active})
	}
	blocks, err = store.LoadTemporaryIPBlocks(now.Add(2 * time.Hour))
	if err != nil {
		t.Fatalf("load after expiry: %v", err)
	}
	if len(blocks) != 0 {
		t.Fatalf("loaded blocks after expiry = %#v, want none", blocks)
	}
}

func TestTemporaryIPBlockCanBeDeleted(t *testing.T) {
	db, err := NewDatabase("sqlite", filepath.Join(t.TempDir(), "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := db.(TemporaryIPBlockStore)
	now := time.Now().UTC().Truncate(time.Second)
	expiresAt := now.Add(time.Hour)
	block := model.IPBlock{IP: "198.51.100.1", Type: model.BlockTypeTemporary, Reason: "request flood", BlockedAt: now, ExpiresAt: &expiresAt, OffenseCount: 1, AutoBlocked: true}
	if err := store.UpsertTemporaryIPBlock(block); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteTemporaryIPBlock(block.IP); err != nil {
		t.Fatal(err)
	}
	blocks, err := store.LoadTemporaryIPBlocks(now)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 0 {
		t.Fatalf("loaded blocks after delete = %#v, want none", blocks)
	}
}
