package database

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckConnectionProbesReadAndWritePaths(t *testing.T) {
	db, err := NewDatabase("sqlite", t.TempDir()+"/probe.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})
	probe, ok := db.(ConnectionProbe)
	if !ok {
		t.Fatal("database does not expose its connection probe")
	}
	if err := probe.CheckConnection(context.Background()); err != nil {
		t.Fatalf("CheckConnection: %v", err)
	}
}

type sqliteCodeError int

func (e sqliteCodeError) Error() string { return "opaque database error" }
func (e sqliteCodeError) Code() int     { return int(e) }

func TestDatabaseAnomalyUsesTypedSQLiteCode(t *testing.T) {
	var anomaly atomic.Pointer[schemaFailure]
	db := &instrumentedSQLDB{driver: "sqlite", anomaly: &anomaly}
	db.recordAnomaly(fmt.Errorf("SQLITE_CORRUPT"))
	if err := db.writeGate(); err != nil {
		t.Fatalf("message text alone triggered database maintenance: %v", err)
	}
	db.recordAnomaly(fmt.Errorf("wrapped: %w", sqliteCodeError(11)))
	if err := db.writeGate(); err == nil {
		t.Fatal("typed SQLITE_CORRUPT result code did not block writes")
	}
}

func TestDatabaseSchemaAnomalyBlocksWritesUntilIntegrityRecovers(t *testing.T) {
	db, err := NewDatabase("sqlite", t.TempDir()+"/anomaly.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})
	store := db.(*SQLiteDB)
	ctx := context.Background()
	if _, err := store.db.ExecContext(ctx, `DROP TABLE owners`); err != nil {
		t.Fatalf("remove required schema table: %v", err)
	}
	if err := store.CheckConnection(ctx); err == nil {
		t.Fatal("integrity check accepted a missing required table")
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO server_state(key,value) VALUES('blocked','yes')`); err == nil {
		t.Fatal("write succeeded while database anomaly was active")
	}
	if _, err := store.db.DB.ExecContext(ctx, `CREATE TABLE owners (id TEXT PRIMARY KEY, created_at INTEGER NOT NULL DEFAULT 0, last_seen_at INTEGER NOT NULL DEFAULT 0, default_visibility INTEGER NOT NULL DEFAULT 0)`); err != nil {
		t.Fatalf("restore required schema table: %v", err)
	}
	if err := store.CheckConnection(ctx); err != nil {
		t.Fatalf("integrity check after repair: %v", err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO server_state(key,value) VALUES('recovered','yes')`); err != nil {
		t.Fatalf("write after database recovery: %v", err)
	}
}

func TestCheckHealthUsesOnlyBoundedConnectionQueries(t *testing.T) {
	db, err := NewDatabase("sqlite", t.TempDir()+"/health-probe.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})
	store := db.(*SQLiteDB)
	if _, err := store.db.ExecContext(context.Background(), `DROP TABLE owners`); err != nil {
		t.Fatalf("remove required schema table: %v", err)
	}
	if err := store.CheckHealth(context.Background()); err != nil {
		t.Fatalf("bounded health probe must remain a connection check: %v", err)
	}
	if err := store.CheckConnection(context.Background()); err == nil {
		t.Fatal("scheduled integrity probe accepted a missing required table")
	}
}

func TestSQLiteUsesWALAndSeparateReadWriteHandles(t *testing.T) {
	db, err := newSQLiteDB(t.TempDir()+"/handles.db", DefaultPool())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})
	if db.db.DB == db.readDB.DB {
		t.Fatal("read and write handles share one sql.DB")
	}
	if got := db.db.Stats().MaxOpenConnections; got != 1 {
		t.Errorf("write handle max open connections = %d, want 1", got)
	}
	if got := db.readDB.Stats().MaxOpenConnections; got != DefaultPool().MaxOpen {
		t.Errorf("read handle max open connections = %d, want %d", got, DefaultPool().MaxOpen)
	}
	var journalMode string
	if err := db.db.QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatalf("read journal mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal mode = %q, want wal", journalMode)
	}
	if _, err := db.readDB.ExecContext(context.Background(), "INSERT INTO server_state(key, value) VALUES('read-only-check', 'unexpected')"); err == nil {
		t.Fatal("read handle accepted a write")
	}
}

func TestSQLiteConcurrentReadersAndWriters(t *testing.T) {
	db, err := newSQLiteDB(t.TempDir()+"/concurrent.db", DefaultPool())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})

	deadline := time.Now().Add(10 * time.Second)
	errors := make(chan error, 40)
	var workers sync.WaitGroup
	for writer := 0; writer < 20; writer++ {
		workers.Add(1)
		go func(writer int) {
			defer workers.Done()
			for iteration := 0; time.Now().Before(deadline); iteration++ {
				key := fmt.Sprintf("writer-%02d-%06d", writer, iteration)
				if _, err := db.db.ExecContext(context.Background(), `INSERT INTO server_state(key,value) VALUES(?,?)`, key, "ok"); err != nil {
					errors <- fmt.Errorf("writer %d: %w", writer, err)
					return
				}
			}
		}(writer)
	}
	for reader := 0; reader < 20; reader++ {
		workers.Add(1)
		go func(reader int) {
			defer workers.Done()
			for time.Now().Before(deadline) {
				var count int
				if err := db.readDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM server_state`).Scan(&count); err != nil {
					errors <- fmt.Errorf("reader %d: %w", reader, err)
					return
				}
			}
		}(reader)
	}
	workers.Wait()
	close(errors)
	for err := range errors {
		t.Error(err)
	}
}

func TestTokenActivityFlushBatchesMetadata(t *testing.T) {
	db, err := newSQLiteDB(t.TempDir()+"/activity.db", DefaultPool())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})

	ctx := context.Background()
	if _, err := db.db.ExecContext(ctx, `INSERT INTO owners(id) VALUES('activity-owner')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, `INSERT INTO api_tokens(owner_id,kind,token_hash,token_prefix,token_suffix,token_enc,resource_type,resource_id,last_used_at) VALUES('activity-owner','primary','hash','prefix','suffix','enc','owner','activity-owner',?)`, time.Now().Unix()-120); err != nil {
		t.Fatal(err)
	}
	var tokenID int64
	if err := db.readDB.QueryRowContext(ctx, `SELECT id FROM api_tokens WHERE token_hash='hash'`).Scan(&tokenID); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	db.queueTokenActivity(tokenID, "activity-owner", now, true)
	db.queueTokenActivity(tokenID, "activity-owner", now.Add(time.Second), true)
	var stored int64
	if err := db.readDB.QueryRowContext(ctx, `SELECT last_used_at FROM api_tokens WHERE id=?`, tokenID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored > now.Unix()-60 {
		t.Fatalf("token activity was written before flush: %d", stored)
	}
	db.flushActivity()
	if err := db.readDB.QueryRowContext(ctx, `SELECT last_used_at FROM api_tokens WHERE id=?`, tokenID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != now.Add(time.Second).Unix() {
		t.Fatalf("last_used_at = %d, want coalesced value %d", stored, now.Add(time.Second).Unix())
	}
	var lastSeen int64
	if err := db.readDB.QueryRowContext(ctx, `SELECT last_seen_at FROM owners WHERE id='activity-owner'`).Scan(&lastSeen); err != nil {
		t.Fatal(err)
	}
	if lastSeen != now.Add(time.Second).Unix() {
		t.Fatalf("last_seen_at = %d, want %d", lastSeen, now.Add(time.Second).Unix())
	}
}

func TestSQLiteRateLimitCountersFlushPeriodically(t *testing.T) {
	db, err := newSQLiteDB(t.TempDir()+"/rate-limit.db", DefaultPool())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})

	now := time.Now().Truncate(time.Second)
	if allowed, _, err := db.CheckRateLimit("activity-key", now, 1, time.Minute); err != nil || !allowed {
		t.Fatalf("first request = allowed %t, err %v", allowed, err)
	}
	if allowed, _, err := db.CheckRateLimit("activity-key", now, 1, time.Minute); err != nil || allowed {
		t.Fatalf("second request = allowed %t, err %v", allowed, err)
	}
	var count int
	if err := db.readDB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM rate_limits`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rate limit rows persisted before flush: %d", count)
	}
	db.flushRateLimits()
	if err := db.readDB.QueryRowContext(context.Background(), `SELECT count FROM rate_limits WHERE key='activity-key'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("persisted count = %d, want 1", count)
	}
	if exceeded, err := db.RateLimitExceeded("activity-key", now, 1, time.Minute); err != nil || !exceeded {
		t.Fatalf("rate limit exceeded = %t, err %v", exceeded, err)
	}
}
