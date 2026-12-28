package database

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func TestDegradedMirrorWriteIsJournaledAndReplayed(t *testing.T) {
	cached, remote := newTestCachedDB(t)
	if err := cached.syncOnce(); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	if err := cached.SetDegraded(true); err != nil {
		t.Fatalf("enter degraded mode: %v", err)
	}
	if err := cached.CreatePaste(cacheTestPaste("offline-write")); err != nil {
		t.Fatalf("write to local mirror: %v", err)
	}
	var journalRows int
	if err := cached.cache.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM mirror_journal`).Scan(&journalRows); err != nil {
		t.Fatal(err)
	}
	if journalRows != 1 {
		t.Fatalf("journal rows = %d, want 1", journalRows)
	}
	if err := cached.syncOnce(); err != nil {
		t.Fatalf("replay and full sync: %v", err)
	}
	if paste, err := remote.GetPasteByID("offline-write"); err != nil || paste == nil {
		t.Fatalf("remote replay result = (%v, %v), want paste", paste, err)
	}
	if degraded, syncing, usable := cached.MirrorStatus(); degraded || syncing || !usable {
		t.Fatalf("mirror status = (%t, %t, %t), want (false, false, true)", degraded, syncing, usable)
	}
	if err := cached.cache.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM mirror_journal`).Scan(&journalRows); err != nil {
		t.Fatal(err)
	}
	if journalRows != 0 {
		t.Fatalf("journal rows after replay = %d, want 0", journalRows)
	}
}

func TestMirrorReplayKeepsRemoteConflict(t *testing.T) {
	cached, remote := newTestCachedDB(t)
	if err := remote.CreatePaste(cacheTestPaste("conflict")); err != nil {
		t.Fatal(err)
	}
	if err := cached.syncOnce(); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	if err := cached.SetDegraded(true); err != nil {
		t.Fatalf("enter degraded mode: %v", err)
	}
	ctx := context.Background()
	if _, err := cached.cache.db.ExecContext(ctx, `UPDATE pastes SET title='local value',updated_at='2001-01-01 00:00:00' WHERE id='conflict'`); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.db.ExecContext(ctx, `UPDATE pastes SET title='remote value',updated_at='2002-01-01 00:00:00' WHERE id='conflict'`); err != nil {
		t.Fatal(err)
	}
	if err := cached.syncOnce(); err != nil {
		t.Fatalf("replay and full sync: %v", err)
	}
	paste, err := remote.GetPasteByID("conflict")
	if err != nil {
		t.Fatal(err)
	}
	if paste.Title != "remote value" {
		t.Fatalf("remote conflict winner title = %q, want remote value", paste.Title)
	}
	conflicts, err := cached.DrainMirrorConflicts()
	if err != nil {
		t.Fatalf("read mirror conflicts: %v", err)
	}
	if len(conflicts) != 1 || conflicts[0].Table != "pastes" || conflicts[0].RowKey == "" {
		t.Fatalf("durable conflict events = %#v, want the paste conflict", conflicts)
	}
	if again, err := cached.DrainMirrorConflicts(); err != nil || len(again) != 1 {
		t.Fatalf("conflict disappeared before audit acknowledgement: %#v", again)
	}
	if err := cached.AcknowledgeMirrorConflicts([]int64{conflicts[0].ID}); err != nil {
		t.Fatalf("acknowledge mirror conflict: %v", err)
	}
	if remaining, err := cached.DrainMirrorConflicts(); err != nil || len(remaining) != 0 {
		t.Fatalf("acknowledged conflicts remain queued: %#v", remaining)
	}
}

func TestDegradedRateLimitsStayInMemory(t *testing.T) {
	cached, _ := newTestCachedDB(t)
	if err := cached.syncOnce(); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	if err := cached.SetDegraded(true); err != nil {
		t.Fatalf("enter degraded mode: %v", err)
	}
	allowed, _, err := cached.CheckRateLimit("degraded-memory", time.Now(), 1, time.Minute)
	if err != nil || !allowed {
		t.Fatalf("first rate check = (%t, %v), want allowed", allowed, err)
	}
	allowed, _, err = cached.CheckRateLimit("degraded-memory", time.Now(), 1, time.Minute)
	if err != nil || allowed {
		t.Fatalf("second rate check = (%t, %v), want limited", allowed, err)
	}
	var persisted int
	if err := cached.cache.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM rate_limits WHERE key='degraded-memory'`).Scan(&persisted); err != nil {
		t.Fatal(err)
	}
	if persisted != 0 {
		t.Fatalf("degraded rate limit persisted %d rows, want memory-only", persisted)
	}
}

func TestMirrorOutageMetadataPersistsItsStartAndCounterBaseline(t *testing.T) {
	cached, _ := newTestCachedDB(t)
	if err := cached.syncOnce(); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	if err := cached.SetDegraded(true); err != nil {
		t.Fatalf("enter degraded mode: %v", err)
	}
	since := cached.MirrorDegradedSince()
	if since.IsZero() {
		t.Fatal("degraded start time was not persisted")
	}
	if replayed, conflicts := cached.MirrorOutageCounts(); replayed != 0 || conflicts != 0 {
		t.Fatalf("initial outage counters = (%d, %d), want (0, 0)", replayed, conflicts)
	}
	cached.incrementMirrorCounter("mirror_replay_total")
	cached.incrementMirrorCounter("mirror_conflict_total")
	if replayed, conflicts := cached.MirrorOutageCounts(); replayed != 0 || conflicts != 0 {
		t.Fatalf("outage baseline changed after increments = (%d, %d), want (0, 0)", replayed, conflicts)
	}
	if cached.MirrorReplayCount() != 1 || cached.ConflictCount() != 1 {
		t.Fatal("mirror recovery totals were not persisted")
	}
	if err := cached.SetDegraded(false); err != nil {
		t.Fatalf("leave degraded mode: %v", err)
	}
	if !cached.MirrorDegradedSince().IsZero() {
		t.Fatal("degraded start time remained after recovery")
	}
}

func TestMirrorEncryptsAndReplaysAppSecrets(t *testing.T) {
	cached, remote := newTestCachedDB(t)
	cached.config.EncryptionKey = bytes.Repeat([]byte{0x5a}, 32)
	want, err := remote.EnsureAppSecret("mirror-secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := cached.syncOnce(); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	var localValue, remoteValue string
	if err := cached.cache.db.QueryRowContext(context.Background(), `SELECT value FROM app_secrets WHERE key='mirror-secret'`).Scan(&localValue); err != nil {
		t.Fatal(err)
	}
	if err := remote.db.QueryRowContext(context.Background(), `SELECT value FROM app_secrets WHERE key='mirror-secret'`).Scan(&remoteValue); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(localValue, "enc:v1:") || localValue == remoteValue {
		t.Fatal("local app secret is not encrypted independently of the remote value")
	}
	if err := cached.SetDegraded(true); err != nil {
		t.Fatal(err)
	}
	got, err := cached.EnsureAppSecret("mirror-secret")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("degraded secret lookup did not match initialized secret: %v", err)
	}
	if err := cached.SetAppSecretValue("mirror-metadata", "before"); err != nil {
		t.Fatal(err)
	}
	if err := cached.SetAppSecretValue("mirror-metadata", "after"); err != nil {
		t.Fatal(err)
	}
	if err := cached.syncOnce(); err != nil {
		t.Fatalf("replay secret metadata: %v", err)
	}
	var replayed string
	if err := remote.db.QueryRowContext(context.Background(), `SELECT value FROM app_secrets WHERE key='mirror-metadata'`).Scan(&replayed); err != nil {
		t.Fatal(err)
	}
	if replayed != "after" {
		t.Fatalf("replayed secret metadata = %q, want after", replayed)
	}
}
