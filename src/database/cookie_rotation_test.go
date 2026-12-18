package database_test

import (
	"bytes"
	"testing"
	"time"
)

func TestCookieSigningKeyRotationGraceAndRetirement(t *testing.T) {
	db := newTestDB(t)
	current, err := db.EnsureAppSecret("cookie_signing_key")
	if err != nil {
		t.Fatal(err)
	}
	rotator, ok := db.(interface {
		RotateCookieSigningKeyIfDue(time.Time, time.Duration, time.Duration) (bool, error)
	})
	if !ok {
		t.Fatal("database does not implement cookie signing key rotation")
	}
	previousProvider, ok := db.(interface {
		PreviousAppSecret(string, time.Time) ([]byte, bool, error)
	})
	if !ok {
		t.Fatal("database does not expose previous app secrets")
	}
	cleanup, ok := db.(interface {
		DeleteExpiredPreviousAppSecrets(time.Time) (int64, error)
	})
	if !ok {
		t.Fatal("database does not retire expired previous secrets")
	}

	now := time.Now().UTC()
	rotated, err := rotator.RotateCookieSigningKeyIfDue(now, -time.Hour, 7*24*time.Hour)
	if err != nil || !rotated {
		t.Fatalf("rotation = %t, %v; want rotation", rotated, err)
	}
	previous, exists, err := previousProvider.PreviousAppSecret("cookie_signing_key", now)
	if err != nil || !exists || !bytes.Equal(previous, current) {
		t.Fatalf("previous key = %x, exists=%t, err=%v", previous, exists, err)
	}
	rotated, err = rotator.RotateCookieSigningKeyIfDue(now.Add(time.Hour), -time.Hour, 7*24*time.Hour)
	if err != nil || rotated {
		t.Fatalf("second rotation = %t, %v; want it blocked during grace", rotated, err)
	}
	deleted, err := cleanup.DeleteExpiredPreviousAppSecrets(now.Add(8 * 24 * time.Hour))
	if err != nil || deleted != 2 {
		t.Fatalf("retired rows = %d, %v; want previous key and deadline", deleted, err)
	}
	if _, exists, err := previousProvider.PreviousAppSecret("cookie_signing_key", now.Add(8*24*time.Hour)); err != nil || exists {
		t.Fatalf("previous key after retirement exists=%t err=%v", exists, err)
	}
}
